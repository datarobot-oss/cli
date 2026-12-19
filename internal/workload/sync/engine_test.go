// Copyright 2026 DataRobot, Inc. and its affiliates.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package sync

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/datarobot/cli/internal/drapi/filesapi"
	"github.com/datarobot/cli/internal/workload"
	"github.com/datarobot/cli/internal/workload/fileops"
	"github.com/datarobot/cli/internal/workload/ignore"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeArtifactStore is the in-memory artifactStore used by engine tests.
// Each test sets only the function fields it needs; the rest panic to
// surface unexpected interactions.
type fakeArtifactStore struct {
	GetFn   func(id string) (*workload.Artifact, error)
	PatchFn func(artifactID, catalogID, catalogVersionID string) error
}

func (f *fakeArtifactStore) Get(id string) (*workload.Artifact, error) {
	if f.GetFn == nil {
		return nil, errors.New("fakeArtifactStore.Get: no GetFn configured")
	}

	return f.GetFn(id)
}

func (f *fakeArtifactStore) PatchCodeRef(artifactID, catalogID, catalogVersionID string) error {
	if f.PatchFn == nil {
		return nil
	}

	return f.PatchFn(artifactID, catalogID, catalogVersionID)
}

// testRepoID is the artifact repository the test artifacts belong to. The
// catalog name must not carry it, so it has to be something an assertion
// can look for and fail on.
const testRepoID = "repo-xyz-789"

func initProject(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir}, wapi.InitOptions{ArtifactID: "art-abc-123"}))

	for rel, body := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}

	return dir
}

func draftArtifact(id, catalogID, versionID string) *workload.Artifact {
	a := &workload.Artifact{ID: id, Name: id, Status: "DRAFT", ArtifactRepositoryID: testRepoID}

	if catalogID == "" {
		return a
	}

	a.Spec = workload.Spec{
		ContainerGroups: []workload.ContainerGroup{
			{Containers: []workload.Container{
				{ImageBuildConfig: &workload.ImageBuildConfig{
					CodeRef: &workload.CodeRef{Datarobot: &workload.DatarobotCodeRef{
						CatalogID:        catalogID,
						CatalogVersionID: versionID,
					}},
				}},
			}},
		},
	}

	return a
}

func TestEngine_Plan_FirstSyncEmptyArtifact(t *testing.T) {
	dir := initProject(t, map[string]string{
		"agent.py":        "print('hi')\n",
		"utils/helper.py": "def help(): pass\n",
	})

	e, err := newWithDeps(wapi.Target{Dir: dir}, Options{}, Deps{
		Files: &fakeFilesClient{},
		Artifacts: &fakeArtifactStore{
			GetFn: func(id string) (*workload.Artifact, error) {
				return draftArtifact(id, "", ""), nil
			},
		},
		Now: time.Now,
	})
	require.NoError(t, err)

	t.Cleanup(func() { _ = e.Close() })

	plan, err := e.Plan()
	require.NoError(t, err)

	uploadPaths := make([]string, 0, len(plan.Uploads))
	for _, fa := range plan.Uploads {
		uploadPaths = append(uploadPaths, fa.Path)
	}

	assert.ElementsMatch(t, []string{".drignore", "agent.py", "utils/helper.py"}, uploadPaths)
	assert.Empty(t, plan.Downloads)
	assert.Empty(t, plan.Deletes)
	assert.Empty(t, plan.Conflicts)
}

func TestEngine_Plan_FastPathUpToDate(t *testing.T) {
	// Fast path must skip AllFiles when artifact codeRef matches
	// lastSyncedVersionId (no drift).
	dir := initProject(t, map[string]string{"agent.py": "x"})

	cfg, err := wapi.Target{Dir: dir}.LoadConfig()
	require.NoError(t, err)

	cid := "cid-1"
	ver := "ver-1"
	cfg.CatalogID = &cid
	cfg.LastSyncedVersionID = &ver

	require.NoError(t, wapi.Target{Dir: dir}.SaveConfig(cfg))

	manifest := wapi.Manifest{Version: wapi.ManifestVersion, Files: map[string]wapi.FileMeta{}}
	notExec := false

	for _, rel := range []string{"agent.py", ".drignore"} {
		hash, size, err := hashLocal(t, dir, rel)
		require.NoError(t, err)

		manifest.Files[rel] = wapi.FileMeta{Hash: hash, Size: size, Executable: &notExec}
	}

	require.NoError(t, wapi.Target{Dir: dir}.SaveManifest(manifest))

	calledAllFiles := false

	e, err := newWithDeps(wapi.Target{Dir: dir}, Options{}, Deps{
		Files: &trackingFilesClient{
			fakeFilesClient: fakeFilesClient{},
			allFilesCalled:  &calledAllFiles,
		},
		Artifacts: &fakeArtifactStore{
			GetFn: func(id string) (*workload.Artifact, error) {
				return draftArtifact(id, cid, ver), nil
			},
		},
		Now: time.Now,
	})
	require.NoError(t, err)

	t.Cleanup(func() { _ = e.Close() })

	plan, err := e.Plan()
	require.NoError(t, err)
	assert.True(t, plan.IsEmpty(), "plan should be empty when local == base == remote: %+v", plan)
	assert.False(t, calledAllFiles, "AllFiles must not be called when not drifted")
}

// lockedEngine is an engine bound to dir whose artifact is immutable. The
// casing is the platform's own inconsistency, and reading it as a draft is the
// failure the fixture exists to catch.
func lockedEngine(t *testing.T, dir string, opts Options) *Engine {
	t.Helper()

	e, err := newWithDeps(wapi.Target{Dir: dir}, opts, Deps{
		Files: &fakeFilesClient{},
		Artifacts: &fakeArtifactStore{
			GetFn: func(id string) (*workload.Artifact, error) {
				return &workload.Artifact{ID: id, Status: "LOCKED"}, nil
			},
		},
		Now: time.Now,
	})
	require.NoError(t, err)

	t.Cleanup(func() { _ = e.Close() })

	return e
}

func TestEngine_Plan_LockedArtifactRejected(t *testing.T) {
	dir := initProject(t, nil)

	e := lockedEngine(t, dir, Options{})

	_, err := e.Plan()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "locked")

	// The remedy is reachable by whoever hit this. A deploy mints a new
	// version and gets past the lock, but the command that does it is behind
	// a feature gate, and `dr artifact code sync` is not.
	assert.NotContains(t, err.Error(), "workload up")
	assert.Contains(t, err.Error(), "dr artifact create")
}

// A preview writes nothing, so the one reason to refuse a locked artifact
// does not apply to it. `dr workload up` asks for exactly this plan before it
// decides what to do with the code, and on a locked version what it decides is
// to mint a new one: refusing the count refuses the deploy that gets past the
// lock.
func TestEngine_Plan_LockedArtifactAllowedForPreviews(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts Options
	}{
		{"dry run", Options{DryRun: true}},
		{"diff", Options{ShowDiffs: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := initProject(t, map[string]string{"app.py": "print('hi')\n"})

			e := lockedEngine(t, dir, tc.opts)

			plan, err := e.Plan()
			require.NoError(t, err)
			require.NotNil(t, plan)

			assert.Contains(t, e.LockedNotice(), "locked",
				"a preview that printed a plan without saying so reads as a sync that is going to work")
		})
	}
}

// The exemption above is for the plan only. Nothing stops a caller planning
// and then executing anyway, and an upload reaching something immutable is
// the one outcome it must never produce.
func TestEngine_Execute_RefusesALockedArtifact(t *testing.T) {
	dir := initProject(t, map[string]string{"app.py": "print('hi')\n"})

	e := lockedEngine(t, dir, Options{DryRun: true})

	plan, err := e.Plan()
	require.NoError(t, err)
	require.False(t, plan.IsEmpty(), "the fixture has to give phase 5 something to refuse")

	_, err = e.Execute(plan)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "locked")
}

func TestEngine_Plan_NotLinked(t *testing.T) {
	dir := t.TempDir()

	e, err := New(wapi.Target{Dir: dir}, Options{})
	require.NoError(t, err)

	_, err = e.Plan()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not linked")
}

func TestEngine_Run_FirstSyncStagePath(t *testing.T) {
	dir := initProject(t, map[string]string{
		"agent.py":        "print('hi')\n",
		"utils/helper.py": "def help(): pass\n",
	})

	fake := &fakeFilesClient{catalogID: "cid-new", stageID: "stage-1", versionID: "ver-1"}

	var patchedArtifactID, patchedCatalogID, patchedVersionID string

	e, err := newWithDeps(wapi.Target{Dir: dir}, Options{Yes: true}, Deps{
		Files: fake,
		Artifacts: &fakeArtifactStore{
			GetFn: func(id string) (*workload.Artifact, error) {
				return draftArtifact(id, "", ""), nil
			},
			PatchFn: func(artifactID, catalogID, catalogVersionID string) error {
				patchedArtifactID = artifactID
				patchedCatalogID = catalogID
				patchedVersionID = catalogVersionID

				return nil
			},
		},
		Now: time.Now,
	})
	require.NoError(t, err)

	t.Cleanup(func() { _ = e.Close() })

	result, err := e.Run()
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Equal(t, "ver-1", result.NewVersion)
	assert.Equal(t, 3, result.UploadedCount, "expect agent.py + utils/helper.py + .drignore")

	assert.Len(t, fake.uploadedFiles, 3)
	assert.Equal(t, []byte("print('hi')\n"), fake.uploadedFiles["agent.py"])

	cfg, err := wapi.Target{Dir: dir}.LoadConfig()
	require.NoError(t, err)
	require.NotNil(t, cfg.CatalogID)
	assert.Equal(t, "cid-new", *cfg.CatalogID)
	require.NotNil(t, cfg.LastSyncedVersionID)
	assert.Equal(t, "ver-1", *cfg.LastSyncedVersionID)

	manifest, err := wapi.Target{Dir: dir}.LoadManifest()
	require.NoError(t, err)
	assert.Len(t, manifest.Files, 3)

	// First-sync stage path must PATCH the artifact's codeRef so the
	// workload picks up the new catalog version. Without it, every
	// successive sync would re-detect drift.
	assert.NotEmpty(t, patchedArtifactID, "PatchArtifactCodeRef must be called after upload")
	assert.Equal(t, "cid-new", patchedCatalogID)
	assert.Equal(t, "ver-1", patchedVersionID)

	// The catalog this sync created is labelled with the artifact's id, so
	// the File Registry row identifies its project instead of showing
	// "Untitled Dataset". The id and not the name: see newCatalogName.
	assert.Equal(t, catalogNameLabel+"art-abc-123", fake.createdCatalogName)
}

// TestEngine_Run_FirstSyncZipPathNamesTheCatalog is the large-change-set
// half of the same guarantee. The two upload paths create a catalog
// through different endpoints, so a name wired into only one of them
// leaves every project over the file threshold on "Untitled Dataset".
func TestEngine_Run_FirstSyncZipPathNamesTheCatalog(t *testing.T) {
	files := make(map[string]string, StageVsZipFileThreshold+1)
	for i := range StageVsZipFileThreshold + 1 {
		files[fmt.Sprintf("mod%02d.py", i)] = fmt.Sprintf("x = %d\n", i)
	}

	dir := initProject(t, files)

	fake := &fakeFilesClient{
		catalogID: "cid-zip",
		versionID: "ver-zip",
	}

	e, err := newWithDeps(wapi.Target{Dir: dir}, Options{Yes: true}, Deps{
		Files: fake,
		Artifacts: &fakeArtifactStore{
			GetFn: func(id string) (*workload.Artifact, error) {
				return draftArtifact(id, "", ""), nil
			},
		},
		Now: time.Now,
	})
	require.NoError(t, err)

	t.Cleanup(func() { _ = e.Close() })

	result, err := e.Run()
	require.NoError(t, err)
	require.NotNil(t, result)

	assert.Equal(t, "ver-zip", result.NewVersion)
	assert.Empty(t, fake.uploadedFiles, "over the threshold the stage path must not run")

	// The zip path names its catalog on the JSON create and then adds the
	// archive to it, rather than naming it on the upload: the upload route
	// rejects a form field it does not know, so a name there would fail the
	// whole sync against a server that predates the parameter.
	assert.Equal(t, catalogNameLabel+"art-abc-123", fake.createdCatalogName)
	assert.Equal(t, "cid-zip", fake.zippedIntoCatalog)
}

// The engine is where the deprecation note is picked up, so this is the level
// that decides whether a command has anything to print. Each case asserts the
// patterns actually took effect as well as what was said: "nothing to report"
// is also what a project with no ignore file at all looks like, so on its own
// it would pass even if the file were never read.
func TestEngine_Plan_IgnoreFileNotice(t *testing.T) {
	t.Run("legacy name is used and reported", func(t *testing.T) {
		dir := legacyProject(t, map[string]string{
			ignore.LegacyFileName: "*.tmp\n",
			"scratch.tmp":         "x",
		})

		e := lockfileEngine(t, dir, noLockfileRunner)

		plan, err := e.Plan()
		require.NoError(t, err)

		assert.NotContains(t, uploadPathsOf(plan), "scratch.tmp", "legacy patterns must still filter")
		assert.Contains(t, e.IgnoreFileNotice(), ignore.LegacyFileName)
	})

	t.Run("current name is used and not reported", func(t *testing.T) {
		// initProject links the project, which writes the current name.
		dir := initProject(t, map[string]string{
			ignore.FileName: "*.tmp\n",
			"scratch.tmp":   "x",
		})

		e := lockfileEngine(t, dir, noLockfileRunner)

		plan, err := e.Plan()
		require.NoError(t, err)

		assert.NotContains(t, uploadPathsOf(plan), "scratch.tmp", "current patterns must filter")
		assert.Empty(t, e.IgnoreFileNotice(), "the current name is not worth a word")
	})
}

// An unreadable ignore file in effect fails the sync rather than falling
// through to the other name. The wrap is what this asserts; the fallback
// behaviour itself is pinned in the ignore package, where it lives.
func TestEngine_Plan_UnreadableIgnoreFileFailsTheSync(t *testing.T) {
	dir := initProject(t, nil)

	// A directory under the current name is unreadable as a file on every
	// platform, unlike a chmod that root and Windows both ignore.
	require.NoError(t, os.Remove(filepath.Join(dir, ignore.FileName)))
	require.NoError(t, os.Mkdir(filepath.Join(dir, ignore.FileName), 0o755))

	e := lockfileEngine(t, dir, noLockfileRunner)

	_, err := e.Plan()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "load ignore patterns")
	assert.Contains(t, err.Error(), ignore.FileName)
}

// legacyProject is a project as it stood before the rename: linked, with the
// old ignore filename and no new one. initProject writes the current-name
// template as part of linking, so the removal is what makes it legacy, and it
// lives here rather than at each call site so that coupling is stated once.
func legacyProject(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := initProject(t, files)
	require.NoError(t, os.Remove(filepath.Join(dir, ignore.FileName)))

	return dir
}

type trackingFilesClient struct {
	fakeFilesClient
	allFilesCalled *bool
}

func (t *trackingFilesClient) AllFiles(cid, vid string) (map[string]filesapi.FileMeta, error) {
	*t.allFilesCalled = true
	return t.fakeFilesClient.AllFiles(cid, vid)
}

func hashLocal(t *testing.T, dir, rel string) (string, int64, error) {
	t.Helper()

	abs := filepath.Join(dir, filepath.FromSlash(rel))

	return fileops.HashFile(abs)
}

// TestNewCatalogName_LabelsTheArtifact pins both halves of the name: a
// label saying what the id is, and the artifact's own id rather than its
// name (which the project may change under an entry that cannot follow) or
// its repository (a separate kind of object in the Workload API).
func TestNewCatalogName_LabelsTheArtifact(t *testing.T) {
	e := &Engine{
		artifact: &workload.Artifact{
			ID:                   "art-abc-123",
			Name:                 "name-should-not-appear",
			ArtifactRepositoryID: testRepoID,
		},
	}

	got := newCatalogName(e)

	assert.Equal(t, "Artifact: art-abc-123", got)
	assert.NotContains(t, got, "name-should-not-appear",
		"naming is create-time only, so a renamable name would go stale in place")
	assert.NotContains(t, got, testRepoID,
		"a repository is a different entity; its id here would name the wrong thing")
}

// TestNewCatalogName_NoID covers an artifact the platform gave no id.
// The name is still worth sending; a label with nothing after it is not.
func TestNewCatalogName_NoID(t *testing.T) {
	e := &Engine{artifact: &workload.Artifact{Name: "bare-artifact"}}

	assert.Equal(t, "bare-artifact", newCatalogName(e))
}

// TestNewCatalogName_NoIDClampsTheFallback keeps the fallback inside what
// the Files API accepts, since an artifact name may run to twenty times
// the limit.
func TestNewCatalogName_NoIDClampsTheFallback(t *testing.T) {
	e := &Engine{artifact: &workload.Artifact{Name: strings.Repeat("a", 400)}}

	assert.Len(t, []rune(newCatalogName(e)), filesapi.CatalogNameMaxLen)
}

// TestNewCatalogName_NoArtifact pins the guard that leaves the name off
// the request entirely rather than sending a label with no id, which would
// name the entry after nothing at all.
func TestNewCatalogName_NoArtifact(t *testing.T) {
	assert.Empty(t, newCatalogName(&Engine{}))
}

func TestEngine_Run_InAnEnvironmentLeavesTheDefaultStateAlone(t *testing.T) {
	dir := initProject(t, map[string]string{"agent.py": "print('hi')\n"})
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir, Env: "staging"}, wapi.InitOptions{ArtifactID: "art-stg-456"}))

	defaultFiles := []string{"config.json", "manifest.json", "history.log"}
	before := make(map[string][]byte, len(defaultFiles))

	for _, name := range defaultFiles {
		data, err := os.ReadFile(filepath.Join(wapi.Target{Dir: dir}.StateDir(), name))
		require.NoError(t, err)

		before[name] = data
	}

	var fetched string

	e, err := newWithDeps(wapi.Target{Dir: dir, Env: "staging"}, Options{Yes: true}, Deps{
		Files: &fakeFilesClient{catalogID: "cid-new", stageID: "stage-1", versionID: "ver-1"},
		Artifacts: &fakeArtifactStore{
			GetFn: func(id string) (*workload.Artifact, error) {
				fetched = id

				return draftArtifact(id, "", ""), nil
			},
		},
		Now: time.Now,
	})
	require.NoError(t, err)

	t.Cleanup(func() { _ = e.Close() })

	_, err = e.Run()
	require.NoError(t, err)

	assert.Equal(t, "art-stg-456", fetched)

	staging, err := wapi.Target{Dir: dir, Env: "staging"}.LoadConfig()
	require.NoError(t, err)
	require.NotNil(t, staging.LastSyncedVersionID)
	assert.Equal(t, "ver-1", *staging.LastSyncedVersionID)

	for _, name := range defaultFiles {
		after, err := os.ReadFile(filepath.Join(wapi.Target{Dir: dir}.StateDir(), name))
		require.NoError(t, err)
		assert.Equal(t, string(before[name]), string(after), name)
	}
}

func TestEngine_Run_NotLinkedInAnEnvironmentNamesItInTheHint(t *testing.T) {
	dir := initProject(t, map[string]string{"agent.py": "print('hi')\n"})

	e, err := newWithDeps(wapi.Target{Dir: dir, Env: "staging"}, Options{Yes: true}, Deps{
		Files:     &fakeFilesClient{},
		Artifacts: &fakeArtifactStore{},
		Now:       time.Now,
	})
	require.NoError(t, err)

	t.Cleanup(func() { _ = e.Close() })

	_, err = e.Run()

	assert.ErrorContains(t, err, "not linked: run 'dr artifact code init <artifact-id> --env staging' first")
}
