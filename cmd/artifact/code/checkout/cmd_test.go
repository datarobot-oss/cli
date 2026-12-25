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

package checkout

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	gosync "sync"
	"testing"

	"github.com/datarobot/cli/internal/drapi/filesapi"
	"github.com/datarobot/cli/internal/workload"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeClient is a minimal in-memory filesapi.Client for cmd-level tests.
// Only the three methods checkout uses are implemented; the rest panic.
// The mutex guards counters + content under any concurrent access.
type fakeClient struct {
	mu gosync.Mutex

	versions   []filesapi.CatalogVersion
	content    map[string][]byte
	executable map[string]bool

	allFilesErr error
	downloadErr error

	allFilesCalls int
	downloadCalls int
}

func (f *fakeClient) ListVersions(_ string, _ int) ([]filesapi.CatalogVersion, error) {
	return f.versions, nil
}

func (f *fakeClient) AllFiles(_, _ string) (map[string]filesapi.FileMeta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.allFilesCalls++

	if f.allFilesErr != nil {
		return nil, f.allFilesErr
	}

	out := make(map[string]filesapi.FileMeta, len(f.content))

	for path, data := range f.content {
		sum := sha256.Sum256(data)
		meta := filesapi.FileMeta{Hash: hex.EncodeToString(sum[:]), Size: int64(len(data))}

		if exec, ok := f.executable[path]; ok {
			meta.Executable = &exec
		}

		out[path] = meta
	}

	return out, nil
}

func (f *fakeClient) DownloadFile(_, _, path string, w io.Writer) (string, int64, error) {
	f.mu.Lock()
	f.downloadCalls++
	err := f.downloadErr
	data, ok := f.content[path]
	f.mu.Unlock()

	if err != nil {
		return "", 0, err
	}

	if !ok {
		return "", 0, errors.New("not found")
	}

	n, err := w.Write(data)

	return "", int64(n), err
}

func (f *fakeClient) callCounts() (all, dl int) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.allFilesCalls, f.downloadCalls
}

// Panicking stubs for the rest of filesapi.Client.
func (*fakeClient) CreateCatalog(string) (*filesapi.CatalogResp, error) { panic("unused") }
func (*fakeClient) CreateStage(string) (*filesapi.StageResp, error)     { panic("unused") }
func (*fakeClient) UploadToStage(string, string, string, int64, bool, io.Reader) error {
	panic("unused")
}

func (*fakeClient) ApplyStage(string, string, string) (*filesapi.ApplyStageResp, error) {
	panic("unused")
}

func (*fakeClient) UploadFromZipExisting(string, string, string, int64, io.Reader) (*filesapi.FromFileResp, error) {
	panic("unused")
}
func (*fakeClient) PollStatus(string) (*filesapi.StatusResp, error) { panic("unused") }
func (*fakeClient) DeleteFiles(string, []string) (*filesapi.DeleteFilesResp, error) {
	panic("unused")
}

func fakeDeps(art *workload.Artifact, fc *fakeClient) Deps {
	return Deps{
		GetArtifact: func(_ string) (*workload.Artifact, error) { return art, nil },
		Files:       fc,
	}
}

func draftArtifact(id string) *workload.Artifact {
	return &workload.Artifact{ID: id, Name: "my-agent", Status: "draft"}
}

func initLinkedDir(t *testing.T, catalogID string) string {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir}, wapi.InitOptions{ArtifactID: "art-abc-123"}))

	if catalogID != "" {
		cfg, err := wapi.Target{Dir: dir}.LoadConfig()
		require.NoError(t, err)

		cfg.CatalogID = &catalogID
		require.NoError(t, wapi.Target{Dir: dir}.SaveConfig(cfg))
	}

	return dir
}

func newTestCmd(t *testing.T, dir string, deps Deps, args []string) (*cobra.Command, *bytes.Buffer) {
	t.Helper()

	cmd := cmdWithDeps(deps)
	cmd.PreRunE = nil

	var buf bytes.Buffer

	cmd.SetOut(&buf)
	cmd.SetErr(&buf)

	require.NoError(t, cmd.Flags().Set("dir", dir))

	cmd.SetArgs(args)

	return cmd, &buf
}

const (
	verA = "abcdef1234567890abcdef1234567890"
	// verAmbiguous shares verA's 8-char prefix "abcdef12", so a query for that
	// prefix matches both — resolveVersion must reject it as ambiguous.
	verAmbiguous = "abcdef12fffffffabcdef12fffffff00"
	verC         = "11112222333344445555666677778888"
)

func TestCheckout_NotLinked(t *testing.T) {
	dir := t.TempDir()

	cmd, _ := newTestCmd(t, dir, Deps{}, []string{"abcdef12"})
	err := cmd.Execute()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "not linked")
	assert.Contains(t, err.Error(), "Run 'dr artifact code init <id>"+manifest.DirFlag(dir)+"' first",
		"the remedy links the project being checked out, not the shell's directory")
}

// The state directory moving out from under a project is the sort of thing a
// user notices, so the migration is not allowed to happen behind their back.
// This pins the wiring from the command through to stderr; the wording itself
// is the wapi package's business.
func TestCheckout_ReportsStateMigration(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, wapi.LegacyDirName)

	require.NoError(t, os.Mkdir(legacy, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(legacy, "config.json"), []byte(`{"artifactId":"art-abc-123"}`), 0o600))

	cmd, buf := newTestCmd(t, dir, Deps{}, []string{"abcdef12"})
	_ = cmd.Execute()

	assert.Contains(t, buf.String(), wapi.LegacyDirName)
	assert.Contains(t, buf.String(), path.Join(wapi.RootDirName, wapi.StateDirName))
	assert.NoDirExists(t, legacy, "and the move actually happened")
}

func TestCheckout_RestoresExecutableBit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no executable bit")
	}

	dir := initLinkedDir(t, "cat-1")

	fc := &fakeClient{
		versions:   []filesapi.CatalogVersion{{ID: verA}},
		content:    map[string][]byte{"run.sh": []byte("#!/bin/sh\n"), "app.py": []byte("x"), "old.py": []byte("y")},
		executable: map[string]bool{"run.sh": true, "app.py": false},
	}

	cmd, _ := newTestCmd(t, dir, fakeDeps(draftArtifact("art-abc-123"), fc), []string{verA})
	require.NoError(t, cmd.Execute())

	checkoutDir := wapi.Target{Dir: dir}.CheckoutDir(verA)

	// Only the executable bits: the rest follow the host's umask.
	for name, want := range map[string]bool{"run.sh": true, "app.py": false, "old.py": false} {
		info, err := os.Stat(filepath.Join(checkoutDir, name))
		require.NoError(t, err)
		assert.Equal(t, want, info.Mode().Perm()&0o111 != 0, name)
	}
}

func TestCheckout_NoCatalog(t *testing.T) {
	dir := initLinkedDir(t, "")

	cmd, _ := newTestCmd(t, dir, Deps{}, []string{"abcdef12"})
	err := cmd.Execute()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "no code has been synced yet")
	assert.Contains(t, err.Error(), "Run 'dr artifact code sync"+manifest.DirFlag(dir)+"' first")
}

// A project with nothing synced has no version to name, so it is refused
// before the question rather than after an answer that could never work.
func TestCheckout_NoCatalogIsRefusedBeforeThePrompt(t *testing.T) {
	deps := Deps{
		PromptVersion: func(string) (string, error) {
			t.Fatal("nothing has been synced, so there is no version to ask for")

			return "", nil
		},
	}

	cmd, buf := newTestCmd(t, initLinkedDir(t, ""), deps, nil)
	err := cmd.Execute()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "no code has been synced yet")
	assert.NotContains(t, buf.String(), "dr artifact code versions", "nor a hint at a command that would fail the same way")
}

func TestCheckout_HappyPath_FullID(t *testing.T) {
	dir := initLinkedDir(t, "cat-1")

	fc := &fakeClient{
		versions: []filesapi.CatalogVersion{{ID: verA}},
		content: map[string][]byte{
			"agent.py":        []byte("print('hello')\n"),
			"utils/helper.py": []byte("def helper(): return 1\n"),
		},
	}

	deps := fakeDeps(draftArtifact("art-abc-123"), fc)

	cmd, buf := newTestCmd(t, dir, deps, []string{verA})

	require.NoError(t, cmd.Execute())

	out := buf.String()
	assert.Contains(t, out, "Downloading version "+verA)
	assert.Contains(t, out, "Checked out to: "+filepath.Join(wapi.RootDirName, wapi.StateDirName, ".checkouts", verA))
	assert.Contains(t, out, "read-only snapshot")

	checkoutDir := wapi.Target{Dir: dir}.CheckoutDir(verA)
	gotAgent, err := os.ReadFile(filepath.Join(checkoutDir, "agent.py"))
	require.NoError(t, err)
	assert.Equal(t, "print('hello')\n", string(gotAgent))

	metaData, err := os.ReadFile(filepath.Join(checkoutDir, ".checkout-meta.json"))
	require.NoError(t, err)

	var meta checkoutMeta
	require.NoError(t, json.Unmarshal(metaData, &meta))
	assert.Equal(t, verA, meta.VersionID)
	assert.Equal(t, 2, meta.FileCount)

	historyData, err := os.ReadFile(filepath.Join(wapi.Target{Dir: dir}.StateDir(), "history.log"))
	require.NoError(t, err)

	lines := bytes.Split(bytes.TrimRight(historyData, "\n"), []byte("\n"))
	require.GreaterOrEqual(t, len(lines), 2, "expected init + checkout entries")

	var entry map[string]any

	require.NoError(t, json.Unmarshal(lines[len(lines)-1], &entry))
	assert.Equal(t, "checkout", entry["op"])
	assert.Equal(t, verA, entry["version"])
	assert.EqualValues(t, 2, entry["files"])

	// Working dir + sync state untouched.
	cfg, err := wapi.Target{Dir: dir}.LoadConfig()
	require.NoError(t, err)
	assert.Nil(t, cfg.LastSyncedVersionID)
}

func TestCheckout_VersionResolution(t *testing.T) {
	cases := []struct {
		name, arg, wantErr, wantID string
		versions                   []filesapi.CatalogVersion
	}{
		{"happy short prefix", "abcdef12", "", verA, []filesapi.CatalogVersion{{ID: verA}, {ID: verC}}},
		{"ambiguous", "abcdef12", "ambiguous", "", []filesapi.CatalogVersion{{ID: verA}, {ID: verAmbiguous}}},
		{"not found", "99999999", `"99999999"`, "", []filesapi.CatalogVersion{{ID: verA}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := initLinkedDir(t, "cat-1")
			fc := &fakeClient{versions: tc.versions, content: map[string][]byte{"x.txt": {0}}}
			deps := fakeDeps(draftArtifact("art-abc-123"), fc)

			cmd, _ := newTestCmd(t, dir, deps, []string{tc.arg})

			err := cmd.Execute()
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)

				return
			}

			require.NoError(t, err)
			assert.DirExists(t, wapi.Target{Dir: dir}.CheckoutDir(tc.wantID))
		})
	}
}

func TestCheckout_RecheckoutRefetches(t *testing.T) {
	dir := initLinkedDir(t, "cat-1")

	fc := &fakeClient{
		versions: []filesapi.CatalogVersion{{ID: verA}},
		content:  map[string][]byte{"a.txt": []byte("first")},
	}

	deps := fakeDeps(draftArtifact("art-abc-123"), fc)

	cmd1, _ := newTestCmd(t, dir, deps, []string{verA})
	require.NoError(t, cmd1.Execute())

	allFilesBefore, downloadBefore := fc.callCounts()

	fc.mu.Lock()
	fc.content["a.txt"] = []byte("second")
	fc.mu.Unlock()

	cmd2, buf := newTestCmd(t, dir, deps, []string{verA})
	require.NoError(t, cmd2.Execute())

	allFilesAfter, downloadAfter := fc.callCounts()

	assert.Contains(t, buf.String(), "Downloading version "+verA)
	assert.Greater(t, allFilesAfter, allFilesBefore, "AllFiles should be re-called on refetch")
	assert.Greater(t, downloadAfter, downloadBefore, "DownloadFile should be re-called on refetch")

	got, err := os.ReadFile(filepath.Join(wapi.Target{Dir: dir}.CheckoutDir(verA), "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "second", string(got))
}

func TestCheckout_JSONOutput(t *testing.T) {
	dir := initLinkedDir(t, "cat-1")

	fc := &fakeClient{
		versions: []filesapi.CatalogVersion{{ID: verA}},
		content:  map[string][]byte{"a.txt": []byte("a"), "b.txt": []byte("bb")},
	}

	deps := fakeDeps(draftArtifact("art-abc-123"), fc)

	cmd, buf := newTestCmd(t, dir, deps, []string{verA})
	require.NoError(t, cmd.Flags().Set("output-format", "json"))

	require.NoError(t, cmd.Execute())

	var got downloadResult
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))

	assert.Equal(t, verA, got.VersionID)
	assert.Equal(t, 2, got.FileCount)
	assert.Equal(t, int64(3), got.TotalSize)
	require.Len(t, got.Files, 2)
	assert.Equal(t, "a.txt", got.Files[0].Path)
	assert.Equal(t, "b.txt", got.Files[1].Path)
}

func TestCheckout_RejectsUnsafePath(t *testing.T) {
	cases := []struct {
		name     string
		path     string
		wantHint string
	}{
		{"parent escape", "../etc/passwd", "escapes project root"},
		{"absolute path", "/etc/passwd", "absolute path not allowed"},
		{"backslash", "evil\\path", "backslash in path"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := initLinkedDir(t, "cat-1")

			fc := &fakeClient{
				versions: []filesapi.CatalogVersion{{ID: verA}},
				content:  map[string][]byte{tc.path: []byte("evil")},
			}

			deps := fakeDeps(draftArtifact("art-abc-123"), fc)

			cmd, _ := newTestCmd(t, dir, deps, []string{verA})

			err := cmd.Execute()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "unsafe path")
			assert.Contains(t, err.Error(), tc.wantHint)

			_, dlCalls := fc.callCounts()
			assert.Zero(t, dlCalls, "DownloadFile must not be called when validation rejects a path")

			assert.NoDirExists(t, wapi.Target{Dir: dir}.CheckoutDir(verA))
		})
	}
}

func TestCheckout_DownloadErrorRemovesPartial(t *testing.T) {
	dir := initLinkedDir(t, "cat-1")

	fc := &fakeClient{
		versions:    []filesapi.CatalogVersion{{ID: verA}},
		content:     map[string][]byte{"a.txt": []byte("a")},
		downloadErr: errors.New("network died"),
	}

	deps := fakeDeps(draftArtifact("art-abc-123"), fc)

	cmd, _ := newTestCmd(t, dir, deps, []string{verA})

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "network died")

	assert.NoDirExists(t, wapi.Target{Dir: dir}.CheckoutDir(verA))
}

func TestCheckout_RecheckoutFailurePreservesOld(t *testing.T) {
	dir := initLinkedDir(t, "cat-1")

	fc := &fakeClient{
		versions: []filesapi.CatalogVersion{{ID: verA}},
		content:  map[string][]byte{"a.txt": []byte("first")},
	}

	deps := fakeDeps(draftArtifact("art-abc-123"), fc)

	cmd1, _ := newTestCmd(t, dir, deps, []string{verA})
	require.NoError(t, cmd1.Execute())

	checkoutDir := wapi.Target{Dir: dir}.CheckoutDir(verA)
	assert.DirExists(t, checkoutDir)

	fc.mu.Lock()
	fc.downloadErr = errors.New("network died")
	fc.mu.Unlock()

	cmd2, _ := newTestCmd(t, dir, deps, []string{verA})
	require.Error(t, cmd2.Execute())

	assert.DirExists(t, checkoutDir, "old snapshot must survive a failed re-checkout")

	got, err := os.ReadFile(filepath.Join(checkoutDir, "a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "first", string(got))
}

func TestCheckout_CleanAll(t *testing.T) {
	dir := initLinkedDir(t, "cat-1")

	require.NoError(t, os.MkdirAll(wapi.Target{Dir: dir}.CheckoutDir(verA), 0o755))
	require.NoError(t, os.MkdirAll(wapi.Target{Dir: dir}.CheckoutDir(verC), 0o755))

	cmd, buf := newTestCmd(t, dir, Deps{}, nil)
	require.NoError(t, cmd.Flags().Set("clean", "true"))

	require.NoError(t, cmd.Execute())

	assert.Contains(t, buf.String(), "Removed 2 checkouts")
	assert.NoDirExists(t, wapi.Target{Dir: dir}.CheckoutsDir())
}

func TestCheckout_CleanOne(t *testing.T) {
	dir := initLinkedDir(t, "cat-1")

	require.NoError(t, os.MkdirAll(wapi.Target{Dir: dir}.CheckoutDir(verA), 0o755))
	require.NoError(t, os.MkdirAll(wapi.Target{Dir: dir}.CheckoutDir(verC), 0o755))

	cmd, buf := newTestCmd(t, dir, Deps{}, []string{verA})
	require.NoError(t, cmd.Flags().Set("clean", "true"))

	require.NoError(t, cmd.Execute())

	assert.Contains(t, buf.String(), "Removed checkout "+verA)
	assert.NoDirExists(t, wapi.Target{Dir: dir}.CheckoutDir(verA))
	assert.DirExists(t, wapi.Target{Dir: dir}.CheckoutDir(verC))
}

func TestCheckout_CleanAllJSONEmptyArray(t *testing.T) {
	dir := initLinkedDir(t, "cat-1")

	cmd, buf := newTestCmd(t, dir, Deps{}, nil)
	require.NoError(t, cmd.Flags().Set("clean", "true"))
	require.NoError(t, cmd.Flags().Set("output-format", "json"))

	require.NoError(t, cmd.Execute())

	var got cleanResult
	require.NoError(t, json.Unmarshal(buf.Bytes(), &got))
	assert.NotNil(t, got.Removed, "Removed must serialize as [] not null")
	assert.Empty(t, got.Removed)
}

func TestCheckout_YesWithoutVersionErrors(t *testing.T) {
	dir := initLinkedDir(t, "cat-1")

	cmd, _ := newTestCmd(t, dir, Deps{}, nil)
	require.NoError(t, cmd.Flags().Set("yes", "true"))

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "version argument is required")
}

func TestCheckout_PromptsForVersionWhenMissing(t *testing.T) {
	dir := initLinkedDir(t, "cat-1")

	fc := &fakeClient{
		versions: []filesapi.CatalogVersion{{ID: verA}},
		content:  map[string][]byte{"a.txt": []byte("a")},
	}

	deps := fakeDeps(draftArtifact("art-abc-123"), fc)

	var promptedLabel string

	deps.PromptVersion = func(label string) (string, error) {
		promptedLabel = label

		return verA, nil
	}

	cmd, stdout := newTestCmd(t, dir, deps, nil)

	var stderr bytes.Buffer

	cmd.SetErr(&stderr)

	require.NoError(t, cmd.Execute())
	assert.Equal(t, "Code version ID", promptedLabel)

	// Help with the question rather than a Next: block, since the command is
	// not done, and on stderr, since stdout is the result document.
	hint := "Run 'dr artifact code versions" + manifest.DirFlag(dir) + "' to list available versions."
	assert.Contains(t, stderr.String(), hint,
		"the hint lists the versions of the project being checked out, not of the shell's directory")
	assert.NotContains(t, stdout.String(), hint)
	assert.NotContains(t, stderr.String(), "Next:")
	assert.DirExists(t, wapi.Target{Dir: dir}.CheckoutDir(verA))
}

func (*fakeClient) SupportsExecutable() bool { return true }

// The download stages into a .tmp-<version>-* sibling of the final snapshot
// dir and swaps it into place. Regression guard for the surrounding-state
// contract: whether the checkout succeeds or fails mid-download, the staging
// directory must be gone from the checkouts parent — renamed away on success,
// removed by the failure defer otherwise.
func TestCheckout_LeavesNoTempDirsInCheckoutsParent(t *testing.T) {
	// Failure first: the download dies mid-way and the staging dir must be
	// cleaned up rather than stranded next to the (absent) snapshot.
	failDir := initLinkedDir(t, "cat-1")

	failing := &fakeClient{
		versions:    []filesapi.CatalogVersion{{ID: verA}},
		content:     map[string][]byte{"a.txt": []byte("a")},
		downloadErr: errors.New("network died"),
	}

	cmd, _ := newTestCmd(t, failDir, fakeDeps(draftArtifact("art-abc-123"), failing), []string{verA})

	require.Error(t, cmd.Execute())

	assertNoTmpStagingDirs(t, failDir)

	// Then success: the staging dir is renamed to the snapshot, so the
	// parent must hold only the snapshot — no staging residue.
	okDir := initLinkedDir(t, "cat-1")

	fc := &fakeClient{
		versions: []filesapi.CatalogVersion{{ID: verA}},
		content:  map[string][]byte{"a.txt": []byte("a")},
	}

	cmd2, _ := newTestCmd(t, okDir, fakeDeps(draftArtifact("art-abc-123"), fc), []string{verA})

	require.NoError(t, cmd2.Execute())

	assertNoTmpStagingDirs(t, okDir)
}

// assertNoTmpStagingDirs fails when any .tmp- prefixed staging directory
// survived a checkout in the project's checkouts parent.
func assertNoTmpStagingDirs(t *testing.T, dir string) {
	t.Helper()

	entries, err := os.ReadDir(wapi.Target{Dir: dir}.CheckoutsDir())
	if os.IsNotExist(err) {
		return
	}

	require.NoError(t, err)

	for _, e := range entries {
		assert.NotContains(t, e.Name(), ".tmp-", "checkout staging directory must not survive the command")
	}
}

func TestCheckout_NoCatalogInAnEnvironmentNamesItInTheHint(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir, Env: "staging"}, wapi.InitOptions{ArtifactID: "art-stg-1"}))

	cmd, _ := newTestCmd(t, dir, Deps{}, []string{"abcdef12", "--env", "staging"})
	err := cmd.Execute()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Run 'dr artifact code sync"+manifest.DirFlag(dir)+" --env staging' first")
}

func TestCheckout_NotLinkedInAnEnvironmentNamesItInTheHint(t *testing.T) {
	dir := initLinkedDir(t, "")

	cmd, _ := newTestCmd(t, dir, Deps{}, []string{"abcdef12", "--env", "staging"})
	err := cmd.Execute()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "Run 'dr artifact code init <id>"+manifest.DirFlag(dir)+" --env staging' first")
}
