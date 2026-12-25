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

package del

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datarobot/cli/cmd/workload/internal/idargs"
	"github.com/datarobot/cli/internal/drapi"
	"github.com/datarobot/cli/internal/workload"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// purgeManifest binds a workload and references two credentials: one setup
// minted for this project, one somebody pointed the file at by hand.
const purgeManifest = `workloadId: 68b0c1d2e3f4a5b6c7d8e9f0
name: my-app
artifact:
  name: my-app-artifact
  spec:
    type: service
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            port: 8080
            imageUri: nginx:latest
            environmentVars:
              - name: API_KEY
                value: dr-credential:68f0cccc0000000000000001/apiToken
              - name: SHARED
                value: dr-credential:68f0cccc0000000000000002/apiToken
`

func readFile(t *testing.T, path string) string {
	t.Helper()

	content, err := os.ReadFile(path)
	require.NoError(t, err)

	return string(content)
}

// purgeFakes wires the four platform calls and records what was deleted.
type purgeFakes struct {
	artifact    *workload.Artifact
	artifactErr error
	deleteErr   error
	credentials map[string]string // id -> name
	// ran is the artifact the workload reports running; the one the tests
	// link by default when empty.
	ran string

	deletedArtifacts   []string
	deletedCredentials []string
}

func installPurge(t *testing.T, f *purgeFakes) {
	t.Helper()

	original := [5]any{getArtifactFn, deleteArtifactFn, getCredentialFn, deleteCredentialFn, getWorkloadFn}

	getWorkloadFn = func(id string) (*workload.Workload, error) {
		ran := f.ran
		if ran == "" {
			ran = "68a0000000000000000000a1"
		}

		return &workload.Workload{ID: id, ArtifactID: ran}, nil
	}
	getArtifactFn = func(string) (*workload.Artifact, error) {
		// A fake that knows no artifact answers as the platform does for one
		// that is gone.
		if f.artifact == nil && f.artifactErr == nil {
			return nil, &drapi.HTTPError{StatusCode: http.StatusNotFound}
		}

		return f.artifact, f.artifactErr
	}
	deleteArtifactFn = func(id string) error {
		if f.deleteErr != nil {
			return f.deleteErr
		}

		f.deletedArtifacts = append(f.deletedArtifacts, id)

		return nil
	}
	getCredentialFn = func(id string) (*workload.Credential, error) {
		name, ok := f.credentials[id]
		if !ok {
			return nil, &drapi.HTTPError{StatusCode: http.StatusNotFound}
		}

		return &workload.Credential{CredentialID: id, Name: name}, nil
	}
	deleteCredentialFn = func(id string) error {
		f.deletedCredentials = append(f.deletedCredentials, id)

		return nil
	}

	t.Cleanup(func() {
		getArtifactFn, _ = original[0].(func(string) (*workload.Artifact, error))
		deleteArtifactFn, _ = original[1].(func(string) error)
		getCredentialFn, _ = original[2].(func(string) (*workload.Credential, error))
		deleteCredentialFn, _ = original[3].(func(string) error)
		getWorkloadFn, _ = original[4].(func(string) (*workload.Workload, error))
	})
}

// purgeIn is the command's tail for a manifest in dir bound to boundID: the
// purge set is read while the workload exists, the binding is cleared, and
// the purge runs.
func purgeIn(t *testing.T, w *bytes.Buffer, dir string) {
	t.Helper()

	set, err := planPurge(idargs.Ref{ID: boundID, Dir: dir})
	require.NoError(t, err)

	clearStaleBinding(w, wapi.Target{Dir: dir}, boundID, true)
	runPurge(w, set)
}

// A purge removes exactly the deploy's leftovers: the credential setup
// minted, the draft artifact, the state directory. The credential someone
// pointed the file at by hand is kept and named, and the manifest keeps its
// environment variables.
func TestPurge_RemovesTheDeploysLeftoversAndKeepsWhatIsNotIts(t *testing.T) {
	dir := t.TempDir()
	path := writeManifest(t, dir, purgeManifest)
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir}, wapi.InitOptions{ArtifactID: "68a0000000000000000000a1"}))

	f := &purgeFakes{
		artifact: &workload.Artifact{ID: "68a0000000000000000000a1", Status: workload.ArtifactStatusDraft},
		credentials: map[string]string{
			"68f0cccc0000000000000001": "my-app/API_KEY",
			"68f0cccc0000000000000002": "team-shared-key",
		},
	}
	installPurge(t, f)

	var buf bytes.Buffer

	purgeIn(t, &buf, dir)

	out := buf.String()
	assert.Contains(t, out, "Removed workloadId")
	assert.Contains(t, out, "Removed credential 68f0cccc0000000000000001 (my-app/API_KEY)")
	assert.Contains(t, out, "Removed artifact 68a0000000000000000000a1")
	assert.Contains(t, out, "Removed "+wapi.Target{Dir: dir}.StateDir())
	assert.Contains(t, out, "Kept credential 68f0cccc0000000000000002 (team-shared-key)")
	assert.Contains(t, out, "not minted by this project")
	assert.NotContains(t, out, "still linked to artifact", "the link note is for a delete that keeps it")

	assert.Equal(t, []string{"68f0cccc0000000000000001"}, f.deletedCredentials)
	assert.Equal(t, []string{"68a0000000000000000000a1"}, f.deletedArtifacts)
	assert.False(t, wapi.Target{Dir: dir}.Exists(), "the state directory is gone")

	content := readFile(t, path)
	assert.Contains(t, content, "dr-credential:PLACEHOLDER/apiToken", "the removed credential's reference is reset, not left dangling")
	assert.Contains(t, content, "dr-credential:68f0cccc0000000000000002/apiToken", "the manifest keeps its variables")
	assert.NotContains(t, content, "workloadId")
}

// A locked artifact cannot be deleted, and one another workload still runs
// is left to that workload; both are named with what to do.
func TestPurge_LeavesALockedOrReferencedArtifactAndSaysWhy(t *testing.T) {
	for name, f := range map[string]*purgeFakes{
		"locked": {artifact: &workload.Artifact{ID: "68a0000000000000000000a1", Status: workload.ArtifactStatusLocked}},
		"referenced": {
			artifact:  &workload.Artifact{ID: "68a0000000000000000000a1", Status: workload.ArtifactStatusDraft},
			deleteErr: &drapi.HTTPError{StatusCode: http.StatusConflict},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeManifest(t, dir, boundManifest)
			require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir}, wapi.InitOptions{ArtifactID: "68a0000000000000000000a1"}))
			installPurge(t, f)

			var buf bytes.Buffer

			purgeIn(t, &buf, dir)

			assert.Contains(t, buf.String(), "Kept artifact 68a0000000000000000000a1")
			assert.Empty(t, f.deletedArtifacts)
			assert.False(t, wapi.Target{Dir: dir}.Exists(), "the state directory still goes: the link was this project's")
		})
	}
}

// An artifact already gone is not a failure: the link to it is what is
// removed, and the message says the artifact was already gone.
func TestPurge_AnArtifactAlreadyGoneIsNotAnError(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, boundManifest)
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir}, wapi.InitOptions{ArtifactID: "68a0000000000000000000a1"}))
	installPurge(t, &purgeFakes{artifactErr: &drapi.HTTPError{StatusCode: http.StatusNotFound}})

	var buf bytes.Buffer

	purgeIn(t, &buf, dir)

	assert.Contains(t, buf.String(), "already gone")
	assert.False(t, wapi.Target{Dir: dir}.Exists())
}

// Without a manifest naming the workload there is nothing to tie leftovers
// to, so a purge removes nothing beyond the workload and says so.
func TestPurge_WithoutAMatchingManifestNothingIsPurged(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, "workloadId: 68b0c1d2e3f4a5b6c7d8e9ff\nname: other\nartifactId: 68b0bbbb0000000000000002\n")
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir}, wapi.InitOptions{ArtifactID: "68a0000000000000000000a1"}))

	f := &purgeFakes{artifact: &workload.Artifact{ID: "68a0000000000000000000a1", Status: workload.ArtifactStatusDraft}}
	installPurge(t, f)

	var buf bytes.Buffer

	purgeIn(t, &buf, dir)

	assert.Contains(t, buf.String(), "Nothing purged")
	assert.Empty(t, f.deletedArtifacts)
	assert.True(t, wapi.Target{Dir: dir}.Exists(), "the state directory belongs to another workload's project")
}

// The confirmation names what a purge removes, so --yes to it is consent to
// all of it; a plain delete asks the same question as before.
func TestDeleteQuestion_PurgeNamesWhatElseGoes(t *testing.T) {
	ref := idargs.Ref{ID: "wl-1"}

	assert.NotContains(t, deleteQuestion(ref, false), "--purge")
	assert.Contains(t, deleteQuestion(ref, true), "the credentials this project minted")
	assert.Contains(t, deleteQuestion(ref, true), "the local state directory")
}

// An artifact another workload still runs is the sign that workload may read
// the same credentials, so they stay with it and the output says so.
func TestPurge_AReferencedArtifactKeepsTheCredentialsToo(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, purgeManifest)
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir}, wapi.InitOptions{ArtifactID: "68a0000000000000000000a1"}))

	f := &purgeFakes{
		artifact:    &workload.Artifact{ID: "68a0000000000000000000a1", Status: workload.ArtifactStatusDraft},
		deleteErr:   &drapi.HTTPError{StatusCode: http.StatusConflict},
		credentials: map[string]string{"68f0cccc0000000000000001": "my-app/API_KEY"},
	}
	installPurge(t, f)

	var buf bytes.Buffer

	purgeIn(t, &buf, dir)

	assert.Contains(t, buf.String(), "Kept the credentials: artifact 68a0000000000000000000a1 survived")
	assert.Empty(t, f.deletedCredentials)
}

// A credential already gone is reported like an artifact already gone: the
// reference is what is removed, not a leftover the user has to deal with.
func TestPurge_ACredentialAlreadyGoneIsNotALeftover(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, purgeManifest)

	f := &purgeFakes{credentials: map[string]string{"68f0cccc0000000000000002": "team-shared-key"}}
	installPurge(t, f)

	var buf bytes.Buffer

	purgeIn(t, &buf, dir)

	assert.Contains(t, buf.String(), "Removed the reference to credential 68f0cccc0000000000000001 for API_KEY, which was already gone")
	assert.NotContains(t, buf.String(), "could not read it")
}

// Without a name the minted pattern is the bare variable name, which is the
// shared credential a purge must never delete.
func TestPurge_AManifestWithNoNameDeletesNoCredential(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, strings.Replace(purgeManifest, "name: my-app\n", "", 1))

	f := &purgeFakes{credentials: map[string]string{"68f0cccc0000000000000001": "API_KEY"}}
	installPurge(t, f)

	var buf bytes.Buffer

	purgeIn(t, &buf, dir)

	assert.Empty(t, f.deletedCredentials)
	assert.Contains(t, buf.String(), "Kept the credentials: the manifest has no name")
}

// A workload the platform does not have is not deleted, so nothing is purged,
// and a --purge run is told rather than left to assume the leftovers went.
func TestHandleDeleteError_NotFoundSaysNothingWasPurged(t *testing.T) {
	var buf bytes.Buffer

	ref := idargs.Ref{ID: boundID}
	err := handleDeleteError(&buf, &drapi.HTTPError{StatusCode: http.StatusNotFound}, ref, true)
	require.NoError(t, err)
	assert.Contains(t, buf.String(), "Nothing purged: the workload was not found here")

	buf.Reset()
	require.NoError(t, handleDeleteError(&buf, &drapi.HTTPError{StatusCode: http.StatusNotFound}, ref, false))
	assert.Empty(t, buf.String(), "a plain delete has nothing to say about leftovers")
}

// A binding the command cannot clear afterwards does not stop the purge: the
// set was read while the workload existed, so the leftovers still go, and
// only the binding is left for the user to fix.
func TestPurge_ABindingThatCannotBeClearedStillPurges(t *testing.T) {
	dir := t.TempDir()
	path := writeManifest(t, dir, "workloadId: "+boundID+"\n")
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir}, wapi.InitOptions{ArtifactID: "68a0000000000000000000a1"}))

	f := &purgeFakes{artifact: &workload.Artifact{ID: "68a0000000000000000000a1", Status: workload.ArtifactStatusDraft}}
	installPurge(t, f)

	var buf bytes.Buffer

	purgeIn(t, &buf, dir)

	assert.Contains(t, buf.String(), "Could not remove workloadId")
	assert.NotContains(t, buf.String(), "Nothing purged")
	assert.Equal(t, []string{"68a0000000000000000000a1"}, f.deletedArtifacts)
	assert.False(t, wapi.Target{Dir: dir}.Exists())
	assert.FileExists(t, path)
}

// A legacy state tree left beside the current one would be found again by
// the next deploy, so a purge removes both.
func TestPurge_RemovesTheLegacyStateTreeToo(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, boundManifest)
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir}, wapi.InitOptions{ArtifactID: "68a0000000000000000000a1"}))

	legacy := filepath.Join(dir, wapi.LegacyDirName)
	require.NoError(t, os.MkdirAll(legacy, 0o755))
	installPurge(t, &purgeFakes{artifact: &workload.Artifact{ID: "68a0000000000000000000a1", Status: workload.ArtifactStatusDraft}})

	var buf bytes.Buffer

	purgeIn(t, &buf, dir)

	assert.NoDirExists(t, legacy)
	assert.False(t, wapi.Target{Dir: dir}.Exists())
	assert.Contains(t, buf.String(), "Removed "+legacy)
}

// The artifact purged is the one the workload ran, read off the workload
// before the delete, not whatever the state directory links: an image-only
// manifest never links one, and a failed roll can leave the link elsewhere.
func TestPurge_RemovesTheArtifactTheWorkloadRanNotTheLink(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, boundManifest)

	f := &purgeFakes{
		ran:      "68a0000000000000000000a9",
		artifact: &workload.Artifact{ID: "68a0000000000000000000a9", Status: workload.ArtifactStatusDraft},
	}
	installPurge(t, f)

	var buf bytes.Buffer

	purgeIn(t, &buf, dir)

	assert.Equal(t, []string{"68a0000000000000000000a9"}, f.deletedArtifacts, "no link, and the artifact still goes")
	assert.Contains(t, buf.String(), "Removed artifact 68a0000000000000000000a9")
}

// A locked artifact survives, and so do its credentials: a locked version
// is the one another workload is most likely running, with the references
// baked into its spec. The same whenever the artifact could not be read or
// could not be deleted.
func TestPurge_CredentialsStayWheneverTheArtifactSurvives(t *testing.T) {
	for name, f := range map[string]*purgeFakes{
		"locked":           {artifact: &workload.Artifact{ID: "68a0000000000000000000a1", Status: workload.ArtifactStatusLocked}},
		"unreadable":       {artifactErr: assert.AnError},
		"delete failed":    {artifact: &workload.Artifact{ID: "68a0000000000000000000a1", Status: workload.ArtifactStatusDraft}, deleteErr: assert.AnError},
		"still referenced": {artifact: &workload.Artifact{ID: "68a0000000000000000000a1", Status: workload.ArtifactStatusDraft}, deleteErr: &drapi.HTTPError{StatusCode: http.StatusConflict}},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeManifest(t, dir, purgeManifest)

			f.credentials = map[string]string{"68f0cccc0000000000000001": "my-app/API_KEY"}
			installPurge(t, f)

			var buf bytes.Buffer

			purgeIn(t, &buf, dir)

			assert.Empty(t, f.deletedCredentials)
			assert.Contains(t, buf.String(), "Kept the credentials: artifact 68a0000000000000000000a1 survived")
		})
	}
}

// A deleted credential leaves a reference the next deploy would refuse, so
// the manifest gets its placeholder back, which the next --sync-env fills.
func TestPurge_ResetsTheReferencesToTheCredentialsItRemoved(t *testing.T) {
	dir := t.TempDir()
	path := writeManifest(t, dir, purgeManifest)

	f := &purgeFakes{
		artifact:    &workload.Artifact{ID: "68a0000000000000000000a1", Status: workload.ArtifactStatusDraft},
		credentials: map[string]string{"68f0cccc0000000000000001": "my-app/API_KEY", "68f0cccc0000000000000002": "team-shared-key"},
	}
	installPurge(t, f)

	var buf bytes.Buffer

	purgeIn(t, &buf, dir)

	content := readFile(t, path)
	assert.Contains(t, content, "dr-credential:PLACEHOLDER/apiToken", "the removed credential's reference is reset")
	assert.Contains(t, content, "dr-credential:68f0cccc0000000000000002/apiToken", "the shared one is untouched")
	assert.Contains(t, buf.String(), "1 credential reference in")
	assert.Contains(t, buf.String(), "reset to PLACEHOLDER")

	parsed, err := manifest.Load(path)
	require.NoError(t, err)
	assert.Contains(t, parsed.PendingEnvNames(), "API_KEY", "the entry reads as unfinished, for --sync-env to finish")
}

// A manifest that cannot be read is told apart from one naming another
// workload: the reason says the file could not be read, not what it names.
func TestPlanPurge_AnUnreadableManifestSaysSo(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, "workloadId: [\n")
	installPurge(t, &purgeFakes{})

	set, err := planPurge(idargs.Ref{ID: boundID, Dir: dir})
	require.NoError(t, err)
	assert.Contains(t, set.reason, "could not be read")
	assert.NotContains(t, set.reason, "names workload")
}
