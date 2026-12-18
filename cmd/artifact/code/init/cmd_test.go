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

package initcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/datarobot/cli/internal/config/viperx"
	core "github.com/datarobot/cli/internal/doctor"
	"github.com/datarobot/cli/internal/drapi"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/datarobot/cli/internal/testutil"
	"github.com/datarobot/cli/internal/workload"
	wldoctor "github.com/datarobot/cli/internal/workload/doctor"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/datarobot/cli/internal/workload/wizard"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func withFakeArtifact(t *testing.T, fn func(string) (*workload.Artifact, error)) {
	t.Helper()

	orig := getArtifactFn
	getArtifactFn = fn

	t.Cleanup(func() { getArtifactFn = orig })
}

// withOfferRelink overrides the interactive relink offer seam.
func withOfferRelink(t *testing.T, fn func(io.Writer, string, string) (string, error)) {
	t.Helper()

	orig := offerRelinkFn
	offerRelinkFn = fn

	t.Cleanup(func() { offerRelinkFn = orig })
}

// withRelinkConfirm overrides the relink confirm builder seam.
func withRelinkConfirm(t *testing.T, fn func(*cobra.Command) wldoctor.RelinkConfirmFunc) {
	t.Helper()

	orig := makeRelinkConfirmFn
	makeRelinkConfirmFn = fn

	t.Cleanup(func() { makeRelinkConfirmFn = orig })
}

// withInteractive forces the interactive path (or non-interactive) by
// overriding the isInteractiveFn seam.
func withInteractive(t *testing.T, interactive bool) {
	t.Helper()

	orig := isInteractiveFn

	if interactive {
		isInteractiveFn = func(*cobra.Command) bool { return true }
	} else {
		isInteractiveFn = func(*cobra.Command) bool { return false }
	}

	t.Cleanup(func() { isInteractiveFn = orig })
}

// withRunRelink overrides the relink execution seam. The override receives
// the context and options that runRelinkFromInit would pass to
// wldoctor.RunRelink, and returns the captured context via the closure.
func withRunRelink(t *testing.T, fn func(context.Context, wldoctor.RelinkOptions) ([]core.Action, error)) {
	t.Helper()

	orig := runRelinkFn
	runRelinkFn = fn

	t.Cleanup(func() { runRelinkFn = orig })
}

// PreRunE is removed because unit tests don't go through auth.
func newTestCmd(t *testing.T, dir string, yes bool, args []string) *cobra.Command {
	t.Helper()

	cmd := Cmd()
	cmd.PreRunE = nil

	cmd.SetArgs(args)
	require.NoError(t, cmd.Flags().Set("dir", dir))

	if yes {
		require.NoError(t, cmd.Flags().Set("yes", "true"))
	}

	return cmd
}

// runCapture executes cmd with captured stdout and stderr buffers wired via
// cmd.SetOut/SetErr so tests can inspect both streams independently.
func runCapture(t *testing.T, cmd *cobra.Command) (stdout, stderr string, err error) {
	t.Helper()

	var stdoutBuf, stderrBuf bytes.Buffer

	cmd.SetOut(&stdoutBuf)
	cmd.SetErr(&stderrBuf)

	err = cmd.Execute()

	return stdoutBuf.String(), stderrBuf.String(), err
}

func fakeArtifact(id, name, status string, codeRef *workload.DatarobotCodeRef) *workload.Artifact {
	art := &workload.Artifact{ID: id, Name: name, Status: status}

	if codeRef != nil {
		art.Spec = workload.Spec{
			ContainerGroups: []workload.ContainerGroup{
				{Containers: []workload.Container{
					{ImageBuildConfig: &workload.ImageBuildConfig{
						CodeRef: &workload.CodeRef{Datarobot: codeRef},
					}},
				}},
			},
		}
	}

	return art
}

func TestCmd_TooManyArgs(t *testing.T) {
	cmd := Cmd()
	cmd.PreRunE = nil
	cmd.SetArgs([]string{"a", "b"})

	err := cmd.Execute()
	require.Error(t, err)
}

func TestRunE_ExistingCodeArtifact_EndToEnd(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		return fakeArtifact(id, "my-agent", "DRAFT", &workload.DatarobotCodeRef{
			CatalogID:        "cat-xyz-789",
			CatalogVersionID: "fedcba0987654321",
		}), nil
	})

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123"})

	out := captureStdout(t, func() {
		require.NoError(t, cmd.Execute())
	})

	assert.Contains(t, out, "Linked to my-agent (art-abc-123) at version fedcba09.")

	cfg, err := wapi.Target{Dir: tmp}.LoadConfig()
	require.NoError(t, err)
	assert.Equal(t, "art-abc-123", cfg.ArtifactID)
	require.NotNil(t, cfg.CatalogID)
	assert.Equal(t, "cat-xyz-789", *cfg.CatalogID)
	assert.Nil(t, cfg.LastSyncedVersionID)

	manifest, err := wapi.Target{Dir: tmp}.LoadManifest()
	require.NoError(t, err)
	assert.Equal(t, wapi.ManifestVersion, manifest.Version)
	assert.Empty(t, manifest.Files)

	historyData, err := os.ReadFile(filepath.Join(wapi.Target{Dir: tmp}.StateDir(), wapi.HistoryFile))
	require.NoError(t, err)

	lines := strings.Split(strings.TrimSpace(string(historyData)), "\n")
	require.Len(t, lines, 1)

	var entry map[string]any

	require.NoError(t, json.Unmarshal([]byte(lines[0]), &entry))
	assert.Equal(t, "init", entry["op"])
	assert.Equal(t, "art-abc-123", entry["artifact"])
	assert.Equal(t, "cat-xyz-789", entry["catalog"])
}

func TestRunE_EmptyArtifact_EndToEnd(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		return fakeArtifact(id, "blank-artifact", "DRAFT", nil), nil
	})

	cmd := newTestCmd(t, tmp, true, []string{"art-empty-001"})

	out := captureStdout(t, func() {
		require.NoError(t, cmd.Execute())
	})

	assert.Contains(t, out, "Linked to empty artifact blank-artifact (art-empty-001).")

	cfg, err := wapi.Target{Dir: tmp}.LoadConfig()
	require.NoError(t, err)
	assert.Equal(t, "art-empty-001", cfg.ArtifactID)
	assert.Nil(t, cfg.CatalogID)
	assert.Nil(t, cfg.LastSyncedVersionID)
}

func TestRunE_LockedArtifact(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		return fakeArtifact(id, "registered", "LOCKED", nil), nil
	})

	cmd := newTestCmd(t, tmp, true, []string{"art-locked-001"})

	_, stderr, err := runCapture(t, cmd)
	require.NoError(t, err)

	assert.True(t, wapi.Target{Dir: tmp}.Exists(), "a locked artifact can be linked to read its code")
	assert.Contains(t, stderr, "dr artifact code checkout")
	assert.NotContains(t, stderr, "dr artifact code sync")
}

func TestRunE_NotFound(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(_ string) (*workload.Artifact, error) {
		return nil, &drapi.HTTPError{StatusCode: 404, URL: "test"}
	})

	cmd := newTestCmd(t, tmp, true, []string{"art-missing-001"})

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "artifact art-missing-001 not found")

	assert.False(t, wapi.Target{Dir: tmp}.Exists())
}

func TestRunE_AlreadyLinked(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{
		ArtifactID: "art-existing-999",
	}))

	// The linked artifact is healthy (exists, not locked, no catalog mismatch
	// since config has no catalogId).
	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		return fakeArtifact(id, "existing-art", "DRAFT", nil), nil
	})

	cmd := newTestCmd(t, tmp, true, []string{"art-new-id"})

	out := captureStdout(t, func() {
		err := cmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "init aborted")
	})

	assert.Contains(t, out, "Already linked to artifact art-existing-999")
	assert.Contains(t, out, "dr artifact code doctor")
	assert.NotContains(t, out, "Delete")
	assert.NotContains(t, out, "re-init")
}

func TestRunE_YesWithoutID(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(_ string) (*workload.Artifact, error) {
		t.Fatal("getArtifactFn must not be called when --yes lacks an ID")

		return nil, nil
	})

	cmd := newTestCmd(t, tmp, true, nil)

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "artifact ID is required when using --yes")
}

func TestCmd_InvalidOutputFormat(t *testing.T) {
	tmp := t.TempDir()
	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--output-format", "yaml"})

	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `invalid output format "yaml"`)
}

func TestRunE_ExistingCodeArtifact_JSONOutput(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		return fakeArtifact(id, "my-agent", "DRAFT", &workload.DatarobotCodeRef{
			CatalogID:        "cat-xyz-789",
			CatalogVersionID: "fedcba0987654321",
		}), nil
	})

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123"})
	require.NoError(t, cmd.Flags().Set("output-format", "json"))

	out := captureStdout(t, func() {
		require.NoError(t, cmd.Execute())
	})

	var result map[string]any

	require.NoError(t, json.Unmarshal([]byte(out), &result))
	assert.Equal(t, "art-abc-123", result["artifactId"])
	assert.Equal(t, "my-agent", result["name"])
	assert.Equal(t, "DRAFT", result["status"])
	assert.Equal(t, "cat-xyz-789", result["catalogId"])
	assert.Equal(t, "fedcba0987654321", result["catalogVersionId"])
	assert.Equal(t, tmp, result["dir"])
}

func TestRunE_EmptyArtifact_JSONOutput(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		return fakeArtifact(id, "blank-artifact", "DRAFT", nil), nil
	})

	cmd := newTestCmd(t, tmp, true, []string{"art-empty-001"})
	require.NoError(t, cmd.Flags().Set("output-format", "json"))

	out := captureStdout(t, func() {
		require.NoError(t, cmd.Execute())
	})

	var result map[string]any

	require.NoError(t, json.Unmarshal([]byte(out), &result))
	assert.Equal(t, "art-empty-001", result["artifactId"])
	assert.Nil(t, result["catalogId"])
	assert.Nil(t, result["catalogVersionId"])
}

func TestRunE_DrapiNon404Passes(t *testing.T) {
	tmp := t.TempDir()

	upstream := errors.New("connection refused")

	withFakeArtifact(t, func(_ string) (*workload.Artifact, error) {
		return nil, upstream
	})

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123"})

	err := cmd.Execute()
	require.Error(t, err)
	assert.ErrorIs(t, err, upstream)
}

func TestRunE_NonInteractiveEnvVar(t *testing.T) {
	tmp := t.TempDir()

	t.Setenv("DATAROBOT_CLI_NON_INTERACTIVE", "true")

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		return fakeArtifact(id, "my-agent", "DRAFT", nil), nil
	})

	cmd := newTestCmd(t, tmp, false, []string{"art-empty-001"})

	require.NoError(t, cmd.Execute())
	assert.True(t, wapi.Target{Dir: tmp}.Exists(), "state dir must be created in non-interactive mode via env var")
}

// TestCmd_DoesNotClobberGlobalYesViper guards against re-introducing the
// global viper.BindPFlag("yes", ...) that would shadow cmd/dotenv's
// identically-keyed binding registered in package init().
func TestCmd_DoesNotClobberGlobalYesViper(t *testing.T) {
	viperx.Reset()
	t.Cleanup(viperx.Reset)

	cmd := Cmd()
	require.NoError(t, cmd.Flags().Set("yes", "true"))

	assert.False(t, viperx.GetBool("yes"),
		"init's --yes must not be bound to global viper key 'yes' (would clobber dotenv)")
}

// ---------------------------------------------------------------------------
// Already-linked branches
// ---------------------------------------------------------------------------

// TestRunE_AlreadyLinked_GoneArtifact_NonInteractive verifies a gone artifact
// (404) in non-interactive mode prints guidance naming doctor --relink,
// never delete advice, state byte-identical.
func TestRunE_AlreadyLinked_GoneArtifact_NonInteractive(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{
		ArtifactID: "art-gone-001",
	}))

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		return nil, &drapi.HTTPError{StatusCode: 404, URL: "test"}
	})

	cmd := newTestCmd(t, tmp, true, []string{"art-gone-001"})

	stdout, _, err := runCapture(t, cmd)

	require.Error(t, err)
	assert.Contains(t, stdout, "art-gone-001")
	assert.Contains(t, stdout, "dr artifact code doctor --relink <new-artifact-id>")
	assert.NotContains(t, stdout, "Delete")
	assert.NotContains(t, stdout, "rm -rf")
	assert.NotContains(t, stdout, "re-init")

	// State byte-identical (no relink performed).
	cfg, cfgErr := wapi.Target{Dir: tmp}.LoadConfig()
	require.NoError(t, cfgErr)
	assert.Equal(t, "art-gone-001", cfg.ArtifactID)
}

// TestRunE_AlreadyLinked_CatalogMismatch_NonInteractive verifies catalog
// mismatch in non-interactive mode points to doctor --relink with the id init
// was given (relinking the same artifact re-pins the catalog), no delete
// advice, state unchanged.
func TestRunE_AlreadyLinked_CatalogMismatch_NonInteractive(t *testing.T) {
	tmp := t.TempDir()

	catA := "cat-original-001"
	catB := "cat-mismatch-002"

	require.NoError(t, os.MkdirAll(wapi.Target{Dir: tmp}.StateDir(), 0o755))

	require.NoError(t, wapi.Target{Dir: tmp}.SaveConfig(wapi.Config{
		ArtifactID: "art-mismatch-001",
		CatalogID:  &catB,
		CreatedAt:  time.Now().UTC(),
		CLIVersion: "test",
	}))
	require.NoError(t, wapi.Target{Dir: tmp}.SaveManifest(wapi.Manifest{
		Version: wapi.ManifestVersion,
		Files:   map[string]wapi.FileMeta{},
	}))

	// The artifact exists but its codeRef.CatalogID is catA (≠ config's catB).
	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		return fakeArtifact(id, "mismatch-art", "DRAFT", &workload.DatarobotCodeRef{
			CatalogID:        catA,
			CatalogVersionID: "ver-001",
		}), nil
	})

	cmd := newTestCmd(t, tmp, true, []string{"art-mismatch-001"})

	stdout, _, err := runCapture(t, cmd)

	require.Error(t, err)
	assert.Contains(t, stdout, "catalog id no longer matches")
	assert.Contains(t, stdout, "dr artifact code doctor --relink art-mismatch-001")
	assert.NotContains(t, stdout, "Delete")
	assert.NotContains(t, stdout, "re-init")

	// State unchanged.
	cfg, cfgErr := wapi.Target{Dir: tmp}.LoadConfig()
	require.NoError(t, cfgErr)
	assert.Equal(t, "art-mismatch-001", cfg.ArtifactID)
	require.NotNil(t, cfg.CatalogID)
	assert.Equal(t, catB, *cfg.CatalogID)
}

// TestRunE_AlreadyLinked_CorruptConfig verifies corrupt config (unreadable
// linked state) reports unreadable, remedy names doctor --relink with the
// given id, never deletion, no fetch, state byte-identical.
func TestRunE_AlreadyLinked_CorruptConfig(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, os.MkdirAll(wapi.Target{Dir: tmp}.StateDir(), 0o755))

	// Write a corrupt config.json.
	require.NoError(t, os.WriteFile(wapi.Target{Dir: tmp}.ConfigPath(), []byte(`{"artifactId":"abc`), 0o600))

	// getArtifactFn must NOT be called (config is unreadable, no fetch).
	withFakeArtifact(t, func(_ string) (*workload.Artifact, error) {
		t.Fatal("getArtifactFn must not be called when config is corrupt")

		return nil, nil
	})

	cmd := newTestCmd(t, tmp, true, []string{"art-some-id"})

	stdout, _, err := runCapture(t, cmd)

	require.Error(t, err)
	assert.Contains(t, stdout, "unreadable")
	assert.Contains(t, stdout, "dr artifact code doctor --relink art-some-id")
	assert.NotContains(t, stdout, "Delete")
	assert.NotContains(t, stdout, "rm -rf")
	assert.NotContains(t, stdout, "re-init")

	// The error wraps the underlying LoadConfig error and includes the config path.
	assert.Contains(t, err.Error(), "config unreadable")
	assert.Contains(t, err.Error(), wapi.Target{Dir: tmp}.ConfigPath(), "error must include the config path")

	// State byte-identical (config still corrupt).
	_, statErr := os.Stat(wapi.Target{Dir: tmp}.ConfigPath())
	require.NoError(t, statErr)
}

// TestRunE_AlreadyLinked_Healthy_JSON verifies a healthy linked artifact in
// JSON mode emits the pinned abort shape on stdout with human text on stderr,
// exit 1, no delete advice.
func TestRunE_AlreadyLinked_Healthy_JSON(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{
		ArtifactID: "art-healthy-001",
	}))

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		return fakeArtifact(id, "healthy-art", "DRAFT", nil), nil
	})

	cmd := newTestCmd(t, tmp, true, []string{"art-other-id"})
	require.NoError(t, cmd.Flags().Set("output-format", "json"))

	stdout, stderr, err := runCapture(t, cmd)

	require.Error(t, err)

	// stdout is pure JSON with the pinned shape.
	var parsed map[string]any

	require.NoError(t, json.Unmarshal([]byte(stdout), &parsed))
	assert.Equal(t, "error", parsed["status"])
	assert.Equal(t, "already-linked", parsed["error"])
	assert.Equal(t, "art-healthy-001", parsed["artifactId"])
	assert.Contains(t, parsed["remedy"], "dr artifact code doctor")

	// stderr has human text, no delete advice.
	assert.Contains(t, stderr, "Already linked to artifact art-healthy-001")
	assert.NotContains(t, stderr, "Delete")
	assert.NotContains(t, stderr, "re-init")
}

// TestRunE_AlreadyLinked_Gone_JSON verifies a gone artifact in JSON mode emits
// the pinned shape with remedy containing doctor --relink, human text to
// stderr, no deletion, exit non-zero, state unchanged.
func TestRunE_AlreadyLinked_Gone_JSON(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{
		ArtifactID: "art-gone-002",
	}))

	withFakeArtifact(t, func(_ string) (*workload.Artifact, error) {
		return nil, &drapi.HTTPError{StatusCode: 404, URL: "test"}
	})

	cmd := newTestCmd(t, tmp, true, []string{"art-gone-002"})
	require.NoError(t, cmd.Flags().Set("output-format", "json"))

	stdout, stderr, err := runCapture(t, cmd)

	require.Error(t, err)

	var parsed map[string]any

	require.NoError(t, json.Unmarshal([]byte(stdout), &parsed))
	assert.Equal(t, "error", parsed["status"])
	assert.Equal(t, "already-linked", parsed["error"])
	assert.Equal(t, "art-gone-002", parsed["artifactId"])
	assert.Contains(t, parsed["remedy"], "doctor --relink")

	assert.NotContains(t, stderr, "Delete")
	assert.NotContains(t, stderr, "re-init")

	// State unchanged.
	cfg, cfgErr := wapi.Target{Dir: tmp}.LoadConfig()
	require.NoError(t, cfgErr)
	assert.Equal(t, "art-gone-002", cfg.ArtifactID)
}

// TestRunE_AlreadyLinked_CorruptConfig_JSON covers the corrupt-config branch
// in JSON mode: pinned shape with null artifactId, remedy doctor --relink.
func TestRunE_AlreadyLinked_CorruptConfig_JSON(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, os.MkdirAll(wapi.Target{Dir: tmp}.StateDir(), 0o755))
	require.NoError(t, os.WriteFile(wapi.Target{Dir: tmp}.ConfigPath(), []byte(`{"artifactId":"abc`), 0o600))

	withFakeArtifact(t, func(_ string) (*workload.Artifact, error) {
		t.Fatal("getArtifactFn must not be called when config is corrupt")

		return nil, nil
	})

	cmd := newTestCmd(t, tmp, true, []string{"art-some-id"})
	require.NoError(t, cmd.Flags().Set("output-format", "json"))

	stdout, stderr, err := runCapture(t, cmd)

	require.Error(t, err)

	var parsed map[string]any

	require.NoError(t, json.Unmarshal([]byte(stdout), &parsed))
	assert.Equal(t, "error", parsed["status"])
	assert.Equal(t, "already-linked", parsed["error"])
	assert.Nil(t, parsed["artifactId"])
	assert.Contains(t, parsed["remedy"], "dr artifact code doctor --relink art-some-id")

	// JSON-mode stderr must include the config path (matching text mode).
	assert.Contains(t, stderr, wapi.Target{Dir: tmp}.ConfigPath(), "JSON stderr must include the config path")
	assert.NotContains(t, stderr, "Delete")
	assert.NotContains(t, stderr, "re-init")
}

// TestRunE_AlreadyLinked_GoneArtifact_RelinkAccept verifies an interactive
// gone-artifact offer accepted drives the full relink (config repointed,
// manifest reset, relink history entry), working tree untouched.
func TestRunE_AlreadyLinked_GoneArtifact_RelinkAccept(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{
		ArtifactID: "art-gone-003",
	}))

	// The linked artifact is gone (404); the new artifact exists and is healthy.
	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		if id == "art-gone-003" {
			return nil, &drapi.HTTPError{StatusCode: 404, URL: "test"}
		}

		return fakeArtifact(id, "new-art", "DRAFT", nil), nil
	})

	// Force the interactive path.
	withInteractive(t, true)

	// Simulate the user accepting the offer and entering a new artifact ID.
	withOfferRelink(t, func(_ io.Writer, notice, _ string) (string, error) {
		assert.Contains(t, notice, "not found")

		return "art-new-003", nil
	})

	// Simulate the user confirming the relink.
	withRelinkConfirm(t, func(_ *cobra.Command) wldoctor.RelinkConfirmFunc {
		return func(_ string) bool { return true }
	})

	cmd := newTestCmd(t, tmp, false, []string{"art-gone-003"})

	stdout, _, err := runCapture(t, cmd)

	require.NoError(t, err)
	assert.Contains(t, stdout, "Relinked to artifact art-new-003")

	// Config repointed.
	cfg, cfgErr := wapi.Target{Dir: tmp}.LoadConfig()
	require.NoError(t, cfgErr)
	assert.Equal(t, "art-new-003", cfg.ArtifactID)
	assert.Nil(t, cfg.LastSyncedVersionID)

	// Manifest reset to empty BASE.
	manifest, manifestErr := wapi.Target{Dir: tmp}.LoadManifest()
	require.NoError(t, manifestErr)
	assert.Empty(t, manifest.Files)
	assert.Nil(t, manifest.SyncedVersionID)

	// History has a relink entry.
	historyData, historyErr := os.ReadFile(filepath.Join(wapi.Target{Dir: tmp}.StateDir(), wapi.HistoryFile))
	require.NoError(t, historyErr)
	assert.Contains(t, string(historyData), `"op":"relink"`)
	assert.Contains(t, string(historyData), `"from":"art-gone-003"`)
	assert.Contains(t, string(historyData), `"to":"art-new-003"`)
}

// TestRunE_AlreadyLinked_GoneArtifact_RelinkDecline verifies an interactive
// gone-artifact offer declined leaves state byte-identical.
func TestRunE_AlreadyLinked_GoneArtifact_RelinkDecline(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{
		ArtifactID: "art-gone-004",
	}))

	withFakeArtifact(t, func(_ string) (*workload.Artifact, error) {
		return nil, &drapi.HTTPError{StatusCode: 404, URL: "test"}
	})

	withInteractive(t, true)

	// Simulate the user declining the offer.
	withOfferRelink(t, func(_ io.Writer, _, _ string) (string, error) {
		return "", nil // declined
	})

	cmd := newTestCmd(t, tmp, false, []string{"art-gone-004"})

	_, _, err := runCapture(t, cmd)

	require.Error(t, err)

	// State byte-identical.
	cfg, cfgErr := wapi.Target{Dir: tmp}.LoadConfig()
	require.NoError(t, cfgErr)
	assert.Equal(t, "art-gone-004", cfg.ArtifactID)

	// No relink history entry.
	historyData, historyErr := os.ReadFile(filepath.Join(wapi.Target{Dir: tmp}.StateDir(), wapi.HistoryFile))
	require.NoError(t, historyErr)
	assert.NotContains(t, string(historyData), `"op":"relink"`)
}

// TestRunE_AlreadyLinked_GoneArtifact_Relink404Target verifies an interactive
// offer accepted but the new artifact ID 404s → abort, state untouched.
func TestRunE_AlreadyLinked_GoneArtifact_Relink404Target(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{
		ArtifactID: "art-gone-005",
	}))

	// Both the old and new artifact IDs 404.
	withFakeArtifact(t, func(_ string) (*workload.Artifact, error) {
		return nil, &drapi.HTTPError{StatusCode: 404, URL: "test"}
	})

	withInteractive(t, true)

	withOfferRelink(t, func(_ io.Writer, _, _ string) (string, error) {
		return "art-also-gone-001", nil
	})

	withRelinkConfirm(t, func(_ *cobra.Command) wldoctor.RelinkConfirmFunc {
		return func(_ string) bool { return true }
	})

	cmd := newTestCmd(t, tmp, false, []string{"art-gone-005"})

	_, stderr, err := runCapture(t, cmd)

	require.Error(t, err)
	assert.Contains(t, stderr, "not found")

	// State untouched.
	cfg, cfgErr := wapi.Target{Dir: tmp}.LoadConfig()
	require.NoError(t, cfgErr)
	assert.Equal(t, "art-gone-005", cfg.ArtifactID)

	historyData, historyErr := os.ReadFile(filepath.Join(wapi.Target{Dir: tmp}.StateDir(), wapi.HistoryFile))
	require.NoError(t, historyErr)
	assert.NotContains(t, string(historyData), `"op":"relink"`)
}

// TestRunE_AlreadyLinked_GoneArtifact_RelinkLockedTarget verifies an
// interactive offer accepted but the new artifact is locked → abort, state
// untouched.
func TestRunE_AlreadyLinked_GoneArtifact_RelinkLockedTarget(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{
		ArtifactID: "art-gone-006",
	}))

	// Old artifact 404; new artifact is locked.
	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		if id == "art-gone-006" {
			return nil, &drapi.HTTPError{StatusCode: 404, URL: "test"}
		}

		return fakeArtifact(id, "locked-target", "LOCKED", nil), nil
	})

	withInteractive(t, true)

	withOfferRelink(t, func(_ io.Writer, _, _ string) (string, error) {
		return "art-locked-target-001", nil
	})

	withRelinkConfirm(t, func(_ *cobra.Command) wldoctor.RelinkConfirmFunc {
		return func(_ string) bool { return true }
	})

	cmd := newTestCmd(t, tmp, false, []string{"art-gone-006"})

	_, stderr, err := runCapture(t, cmd)

	require.Error(t, err)
	assert.Contains(t, stderr, "locked")

	// State untouched.
	cfg, cfgErr := wapi.Target{Dir: tmp}.LoadConfig()
	require.NoError(t, cfgErr)
	assert.Equal(t, "art-gone-006", cfg.ArtifactID)
}

// TestRunE_AlreadyLinked_CatalogMismatch_RelinkAccept verifies a catalog
// mismatch interactive offer accepted drives the full relink.
func TestRunE_AlreadyLinked_CatalogMismatch_RelinkAccept(t *testing.T) {
	tmp := t.TempDir()

	catA := "cat-original-003"
	catB := "cat-mismatch-003"

	require.NoError(t, os.MkdirAll(wapi.Target{Dir: tmp}.StateDir(), 0o755))

	require.NoError(t, wapi.Target{Dir: tmp}.SaveConfig(wapi.Config{
		ArtifactID: "art-mismatch-003",
		CatalogID:  &catB,
		CreatedAt:  time.Now().UTC(),
		CLIVersion: "test",
	}))
	require.NoError(t, wapi.Target{Dir: tmp}.SaveManifest(wapi.Manifest{
		Version: wapi.ManifestVersion,
		Files:   map[string]wapi.FileMeta{},
	}))

	// The artifact exists but its codeRef.CatalogID is catA (≠ config's catB).
	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		if id == "art-mismatch-003" {
			return fakeArtifact(id, "mismatch-art", "DRAFT", &workload.DatarobotCodeRef{
				CatalogID:        catA,
				CatalogVersionID: "ver-001",
			}), nil
		}

		return fakeArtifact(id, "new-art", "DRAFT", nil), nil
	})

	withInteractive(t, true)

	withOfferRelink(t, func(_ io.Writer, notice, _ string) (string, error) {
		assert.Contains(t, notice, "mismatch")

		return "art-new-mismatch-001", nil
	})

	withRelinkConfirm(t, func(_ *cobra.Command) wldoctor.RelinkConfirmFunc {
		return func(_ string) bool { return true }
	})

	cmd := newTestCmd(t, tmp, false, []string{"art-mismatch-003"})

	stdout, _, err := runCapture(t, cmd)

	require.NoError(t, err)
	assert.Contains(t, stdout, "Relinked to artifact art-new-mismatch-001")

	cfg, cfgErr := wapi.Target{Dir: tmp}.LoadConfig()
	require.NoError(t, cfgErr)
	assert.Equal(t, "art-new-mismatch-001", cfg.ArtifactID)
}

// TestRunE_AlreadyLinked_RelinkJSON verifies an interactive relink offer in
// JSON mode — stdout is pure JSON describing the relink result,
// prompts/warnings to stderr, exit 0.
func TestRunE_AlreadyLinked_RelinkJSON(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{
		ArtifactID: "art-gone-007",
	}))

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		if id == "art-gone-007" {
			return nil, &drapi.HTTPError{StatusCode: 404, URL: "test"}
		}

		return fakeArtifact(id, "new-art", "DRAFT", nil), nil
	})

	withInteractive(t, true)

	withOfferRelink(t, func(_ io.Writer, _, _ string) (string, error) {
		return "art-new-007", nil
	})

	withRelinkConfirm(t, func(_ *cobra.Command) wldoctor.RelinkConfirmFunc {
		return func(_ string) bool { return true }
	})

	cmd := newTestCmd(t, tmp, false, []string{"art-gone-007"})
	require.NoError(t, cmd.Flags().Set("output-format", "json"))

	stdout, _, err := runCapture(t, cmd)

	require.NoError(t, err)

	// stdout is pure JSON.
	var parsed map[string]any

	require.NoError(t, json.Unmarshal([]byte(stdout), &parsed))
	assert.Equal(t, "ok", parsed["status"])
	assert.Equal(t, "art-new-007", parsed["artifactId"])
}

// A relink that repointed config.json but failed a later write leaves the
// project on the new id, so the JSON names that id and the --fix that finishes
// the repair, not the old id and a fresh relink.
func TestRunE_AlreadyLinked_PartialRelinkJSON(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{
		ArtifactID: "art-gone-008",
	}))

	withFakeArtifact(t, func(_ string) (*workload.Artifact, error) {
		return nil, &drapi.HTTPError{StatusCode: 404, URL: "test"}
	})

	withInteractive(t, true)

	withOfferRelink(t, func(_ io.Writer, _, _ string) (string, error) {
		return "art-new-008", nil
	})

	withRunRelink(t, func(_ context.Context, _ wldoctor.RelinkOptions) ([]core.Action, error) {
		return []core.Action{{Status: core.ActionPerformed, Reason: "repointed config.json"}}, wldoctor.ErrRelinkPartial
	})

	cmd := newTestCmd(t, tmp, false, []string{"art-gone-008"})
	require.NoError(t, cmd.Flags().Set("output-format", "json"))

	stdout, _, err := runCapture(t, cmd)

	require.Error(t, err)

	var parsed map[string]any

	require.NoError(t, json.Unmarshal([]byte(stdout), &parsed))
	assert.Equal(t, "art-new-008", parsed["artifactId"])
	assert.Equal(t, "dr artifact code doctor --fix"+manifest.DirFlag(tmp), parsed["remedy"])
}

// TestRunE_AlreadyLinked_NoDeleteAdvice is the grep guard: no init output
// path advises deleting .datarobot/workload/ or .wapi state.
func TestRunE_AlreadyLinked_NoDeleteAdvice(t *testing.T) {
	badSubstrings := []string{"Delete ", "rm -rf", "remove the state", "to re-init"}

	// Branch 1: healthy abort (text).
	t.Run("healthy_text", func(t *testing.T) {
		tmp := t.TempDir()

		require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{ArtifactID: "art-1"}))

		withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
			return fakeArtifact(id, "h", "DRAFT", nil), nil
		})

		cmd := newTestCmd(t, tmp, true, []string{"art-x"})

		stdout, stderr, _ := runCapture(t, cmd)

		for _, bad := range badSubstrings {
			assert.NotContains(t, stdout, bad, "stdout must not contain %q", bad)
			assert.NotContains(t, stderr, bad, "stderr must not contain %q", bad)
		}
	})

	// Branch 2: gone guidance (text).
	t.Run("gone_text", func(t *testing.T) {
		tmp := t.TempDir()

		require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{ArtifactID: "art-2"}))

		withFakeArtifact(t, func(_ string) (*workload.Artifact, error) {
			return nil, &drapi.HTTPError{StatusCode: 404, URL: "test"}
		})

		cmd := newTestCmd(t, tmp, true, []string{"art-2"})

		stdout, stderr, _ := runCapture(t, cmd)

		for _, bad := range badSubstrings {
			assert.NotContains(t, stdout, bad, "stdout must not contain %q", bad)
			assert.NotContains(t, stderr, bad, "stderr must not contain %q", bad)
		}
	})

	// Branch 3: corrupt config (text).
	t.Run("corrupt_text", func(t *testing.T) {
		tmp := t.TempDir()

		require.NoError(t, os.MkdirAll(wapi.Target{Dir: tmp}.StateDir(), 0o755))
		require.NoError(t, os.WriteFile(wapi.Target{Dir: tmp}.ConfigPath(), []byte(`{`), 0o600))

		withFakeArtifact(t, func(_ string) (*workload.Artifact, error) {
			return nil, nil
		})

		cmd := newTestCmd(t, tmp, true, []string{"art-3"})

		stdout, stderr, _ := runCapture(t, cmd)

		for _, bad := range badSubstrings {
			assert.NotContains(t, stdout, bad, "stdout must not contain %q", bad)
			assert.NotContains(t, stderr, bad, "stderr must not contain %q", bad)
		}
	})

	// Branch 4: healthy abort (JSON).
	t.Run("healthy_json", func(t *testing.T) {
		tmp := t.TempDir()

		require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{ArtifactID: "art-4"}))

		withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
			return fakeArtifact(id, "h", "DRAFT", nil), nil
		})

		cmd := newTestCmd(t, tmp, true, []string{"art-x"})
		require.NoError(t, cmd.Flags().Set("output-format", "json"))

		stdout, stderr, _ := runCapture(t, cmd)

		for _, bad := range badSubstrings {
			assert.NotContains(t, stdout, bad, "stdout must not contain %q", bad)
			assert.NotContains(t, stderr, bad, "stderr must not contain %q", bad)
		}
	})

	// Branch 5: gone guidance (JSON).
	t.Run("gone_json", func(t *testing.T) {
		tmp := t.TempDir()

		require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{ArtifactID: "art-5"}))

		withFakeArtifact(t, func(_ string) (*workload.Artifact, error) {
			return nil, &drapi.HTTPError{StatusCode: 404, URL: "test"}
		})

		cmd := newTestCmd(t, tmp, true, []string{"art-5"})
		require.NoError(t, cmd.Flags().Set("output-format", "json"))

		stdout, stderr, _ := runCapture(t, cmd)

		for _, bad := range badSubstrings {
			assert.NotContains(t, stdout, bad, "stdout must not contain %q", bad)
			assert.NotContains(t, stderr, bad, "stderr must not contain %q", bad)
		}
	})
}

// TestRunE_AlreadyLinked_RelinkAccept_PropagatesContext verifies the
// interactive relink-from-init path propagates the cobra command's context to
// RunRelink (previously passed context.Background()). The test overrides the
// runRelinkFn seam to capture the context received by the relink call and
// asserts it is the exact cmd.Context() value — not context.Background(). A
// sentinel value makes the check falsifiable: reverting to
// context.Background() drops the sentinel and the test fails.
func TestRunE_AlreadyLinked_RelinkAccept_PropagatesContext(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, wapi.Initialize(wapi.Target{Dir: tmp}, wapi.InitOptions{
		ArtifactID: "art-ctx-001",
	}))

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		if id == "art-ctx-001" {
			return nil, &drapi.HTTPError{StatusCode: 404, URL: "test"}
		}

		return fakeArtifact(id, "new-art", "DRAFT", nil), nil
	})

	withInteractive(t, true)

	withOfferRelink(t, func(_ io.Writer, _, _ string) (string, error) {
		return "art-ctx-002", nil
	})

	withRelinkConfirm(t, func(_ *cobra.Command) wldoctor.RelinkConfirmFunc {
		return func(_ string) bool { return true }
	})

	// Use a context with a sentinel value so we can distinguish it from
	// context.Background() and verify it is the exact cmd.Context().
	type ctxKey struct{}

	sentinel := &struct{}{}

	ctx := context.WithValue(context.Background(), ctxKey{}, sentinel)

	var capturedCtx context.Context

	withRunRelink(t, func(receivedCtx context.Context, opts wldoctor.RelinkOptions) ([]core.Action, error) {
		capturedCtx = receivedCtx

		// Delegate to the real RunRelink so the relink actually executes.
		return wldoctor.RunRelink(receivedCtx, opts)
	})

	cmd := newTestCmd(t, tmp, false, []string{"art-ctx-001"})

	cmd.SetContext(ctx)

	_, _, err := runCapture(t, cmd)

	require.NoError(t, err)

	// The captured context must be the exact cmd.Context() — not
	// context.Background(). If the code reverted to context.Background(),
	// the sentinel value would be absent and this check would fail.
	require.NotNil(t, capturedCtx, "runRelinkFn must have been called")

	assert.Equal(t, ctx, capturedCtx,
		"the context passed to RunRelink must be cmd.Context(), not context.Background()")

	assert.Equal(t, sentinel, capturedCtx.Value(ctxKey{}),
		"the sentinel value from cmd.Context() must propagate to RunRelink")

	// Verify the relink actually succeeded (proves the real RunRelink ran).
	cfg, cfgErr := wapi.Target{Dir: tmp}.LoadConfig()
	require.NoError(t, cfgErr)
	assert.Equal(t, "art-ctx-002", cfg.ArtifactID, "relink must have repointed to the new artifact")
}

// Without a terminal and without --yes nobody can answer the relink warning,
// so it declines rather than rewriting config.json; --yes is the consent.
// go test never has a terminal on stdin.
func TestMakeInitRelinkConfirm_NoTerminalNeedsYes(t *testing.T) {
	t.Setenv("DATAROBOT_CLI_NON_INTERACTIVE", "")

	tmp := t.TempDir()

	var stderr bytes.Buffer

	declining := newTestCmd(t, tmp, false, nil)
	declining.SetErr(&stderr)

	assert.False(t, makeInitRelinkConfirm(declining)("this replaces config.json"))
	assert.Contains(t, stderr.String(), "this replaces config.json", "the warning still prints")

	consenting := newTestCmd(t, tmp, true, nil)
	consenting.SetErr(&stderr)

	assert.True(t, makeInitRelinkConfirm(consenting)("this replaces config.json"))
}

const manifestWorkloadDoc = `{"name": "canvas-agent", "artifactId": "art-run-1",
	"runtime": {"containerGroups": [{"name": "default", "replicaCount": 1,
		"containers": [{"name": "primary", "resourceAllocation": {"cpu": 0.5, "memory": "512MB"}}]}]}}`

const manifestArtifactDoc = `{"name": "canvas-agent-artifact", "type": "service", "artifactRepositoryId": "repo-1",
	"spec": {"containerGroups": [{"name": "default", "containers": [{
		"name": "primary", "primary": true, "port": 8080,
		"imageBuildConfig": {"dockerfile": {"source": "provided", "path": "./Dockerfile"}},
		"environmentVars": [
			{"name": "TOKEN", "source": "dr-credential", "drCredentialId": "68f0cccc0000000000000003", "key": "apiToken"}
		]}]}]}}`

func withFakeLive(t *testing.T, workloadRaw, artifactRaw string) {
	t.Helper()

	decode := func(raw string) func(string) (workload.Document, error) {
		return func(string) (workload.Document, error) {
			var doc workload.Document

			return doc, json.Unmarshal([]byte(raw), &doc)
		}
	}

	t.Cleanup(wizard.SetLiveFnsForTest(decode(workloadRaw), decode(artifactRaw)))
}

func fakeLineageArtifact(id string) *workload.Artifact {
	art := fakeArtifact(id, "canvas-agent-artifact", "DRAFT", nil)
	art.ArtifactRepositoryID = "repo-1"

	return art
}

func TestRunE_WithManifest_WritesAnUnboundManifestBesideTheLink(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })
	withFakeLive(t, manifestWorkloadDoc, manifestArtifactDoc)

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest", "--workload-id", "68b0c1d2e3f4a5b6c7d8e9f0"})

	_, stderr, err := runCapture(t, cmd)
	require.NoError(t, err)

	assert.Contains(t, stderr, "Wrote ")
	assert.Contains(t, stderr, "1 credential reference name PLACEHOLDER")

	written, err := os.ReadFile(filepath.Join(tmp, manifest.FileName))
	require.NoError(t, err)

	assert.NotContains(t, string(written), "workloadId")
	assert.NotContains(t, string(written), "68f0cccc0000000000000003")
	assert.Contains(t, string(written), "PLACEHOLDER")

	cfg, err := wapi.Target{Dir: tmp}.LoadConfig()
	require.NoError(t, err)
	assert.Equal(t, "art-abc-123", cfg.ArtifactID)
}

func TestRunE_WithManifest_JSONReportsTheFile(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })
	withFakeLive(t, manifestWorkloadDoc, manifestArtifactDoc)

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest", "--workload-id", "68b0c1d2e3f4a5b6c7d8e9f0", "--output-format", "json"})

	out := captureStdout(t, func() { require.NoError(t, cmd.Execute()) })

	var result map[string]any

	require.NoError(t, json.Unmarshal([]byte(out), &result))
	assert.Equal(t, filepath.Join(tmp, manifest.FileName), result["manifestPath"])
	assert.InDelta(t, 1, result["manifestCredentialsPending"], 0)
	assert.Equal(t, manifestWritten, result["manifestStatus"])
}

func TestRunE_WithoutManifest_JSONShapeIsUnchanged(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeArtifact(id, "blank", "DRAFT", nil), nil })

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--output-format", "json"})

	out := captureStdout(t, func() { require.NoError(t, cmd.Execute()) })

	assert.NotContains(t, out, "manifestPath")
	assert.NotContains(t, out, "manifestCredentialsPending")
	assert.NotContains(t, out, "manifestStatus")
}

func TestRunE_WithManifest_UnknownWorkloadLinksNothing(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })

	t.Cleanup(wizard.SetLiveFnsForTest(
		func(string) (workload.Document, error) { return nil, errors.New("not found") },
		func(string) (workload.Document, error) { return nil, nil }))

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest", "--workload-id", "68b0c1d2e3f4a5b6c7d8e9f0"})

	_, _, err := runCapture(t, cmd)

	require.Error(t, err)
	assert.False(t, wapi.Target{Dir: tmp}.Exists(), "a workload id that does not resolve must not leave a link behind")
	assert.NoFileExists(t, filepath.Join(tmp, manifest.FileName))
}

func TestRunE_WithManifest_KeepsAnExistingManifest(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, os.WriteFile(filepath.Join(tmp, manifest.FileName), []byte("name: mine\n"), 0o600))

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })
	withFakeLive(t, manifestWorkloadDoc, manifestArtifactDoc)

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest", "--workload-id", "68b0c1d2e3f4a5b6c7d8e9f0"})

	_, stderr, err := runCapture(t, cmd)

	require.NoError(t, err)
	assert.Contains(t, stderr, "already exists and was left as it is")

	kept, err := os.ReadFile(filepath.Join(tmp, manifest.FileName))
	require.NoError(t, err)
	assert.Equal(t, "name: mine\n", string(kept))
	assert.True(t, wapi.Target{Dir: tmp}.Exists(), "the link is still made")
}

func TestRunE_WithManifest_LockedArtifactPointsAtCheckoutAndHowToDeployElsewhere(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		art := fakeLineageArtifact(id)
		art.Status = "LOCKED"

		return art, nil
	})
	withFakeLive(t, manifestWorkloadDoc, manifestArtifactDoc)

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest", "--workload-id", "68b0c1d2e3f4a5b6c7d8e9f0"})

	_, stderr, err := runCapture(t, cmd)
	require.NoError(t, err)

	assert.Contains(t, stderr, "dr artifact code checkout")
	assert.Contains(t, stderr, "To deploy this to another install, delete")
	assert.True(t, wapi.Target{Dir: tmp}.Exists())
	assert.FileExists(t, filepath.Join(tmp, manifest.FileName))
}

// withFakeFind answers the lookup of workloads by artifact with those that match.
func withFakeFind(t *testing.T, all ...workload.Workload) {
	t.Helper()

	orig := findWorkloadsFn
	findWorkloadsFn = func(artifactID string) ([]workload.Workload, error) {
		var found []workload.Workload

		for _, w := range all {
			if w.ArtifactID == artifactID {
				found = append(found, w)
			}
		}

		return found, nil
	}

	t.Cleanup(func() { findWorkloadsFn = orig })
}

func TestRunE_BareWithManifest_UsesTheWorkloadThatRunsTheArtifact(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })
	withFakeLive(t, manifestWorkloadDoc, manifestArtifactDoc)
	withFakeFind(t,
		workload.Workload{ID: "68b0000000000000000000a1", Name: "other", ArtifactID: "art-other"},
		workload.Workload{ID: "68b0c1d2e3f4a5b6c7d8e9f0", Name: "canvas-agent", Status: "running", ArtifactID: "art-abc-123"})

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest"})

	_, stderr, err := runCapture(t, cmd)
	require.NoError(t, err)

	assert.Contains(t, stderr, "Wrote ")
	assert.FileExists(t, filepath.Join(tmp, manifest.FileName))
	assert.True(t, wapi.Target{Dir: tmp}.Exists())
}

func TestRunE_BareWithManifest_NoWorkloadNamesTheEnvironmentsFile(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })
	withFakeFind(t)

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest", "--env", "staging"})

	_, stderr, err := runCapture(t, cmd)
	require.NoError(t, err)

	assert.Contains(t, stderr, "so no .datarobot.staging.yaml was written")
}

func TestRunE_BareWithManifest_NoWorkloadStillLinks(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })
	withFakeFind(t, workload.Workload{ID: "68b0000000000000000000a1", ArtifactID: "art-other"})

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest"})

	_, stderr, err := runCapture(t, cmd)
	require.NoError(t, err)

	assert.Contains(t, stderr, "No workload runs artifact art-abc-123")
	assert.Contains(t, stderr, "--workload-id")
	assert.NoFileExists(t, filepath.Join(tmp, manifest.FileName))
	assert.True(t, wapi.Target{Dir: tmp}.Exists(), "an artifact that was never deployed can still be linked")
}

func TestRunE_BareWithManifest_SeveralWorkloadsStopBeforeLinking(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })
	withFakeFind(t,
		workload.Workload{ID: "68b0000000000000000000a1", Name: "first", Status: "running", ArtifactID: "art-abc-123"},
		workload.Workload{ID: "68b0000000000000000000a2", Name: "second", Status: "stopped", ArtifactID: "art-abc-123"})

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest"})

	_, _, err := runCapture(t, cmd)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "2 workloads run artifact art-abc-123")
	assert.Contains(t, err.Error(), "68b0000000000000000000a1  first (running)")
	assert.Contains(t, err.Error(), "68b0000000000000000000a2  second (stopped)")
	assert.False(t, wapi.Target{Dir: tmp}.Exists(), "choosing silently would write the wrong file, so nothing is linked")
}

func TestRunE_WorkloadIDWithoutWithManifestIsRefused(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--workload-id", "68b0c1d2e3f4a5b6c7d8e9f0"})

	_, _, err := runCapture(t, cmd)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "--workload-id only applies with --with-manifest")
	assert.False(t, wapi.Target{Dir: tmp}.Exists())
}

func TestRunE_WithManifest_WarnsWhenTheWorkloadRunsAnotherLineage(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) {
		art := fakeLineageArtifact(id)
		art.ArtifactRepositoryID = "repo-other"

		return art, nil
	})
	withFakeLive(t, manifestWorkloadDoc, manifestArtifactDoc)

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest", "--workload-id", "68b0c1d2e3f4a5b6c7d8e9f0"})

	_, stderr, err := runCapture(t, cmd)
	require.NoError(t, err)

	assert.Contains(t, stderr, "different artifact lineage")
	assert.FileExists(t, filepath.Join(tmp, manifest.FileName))
}

func manifestStatusOf(t *testing.T, out string) any {
	t.Helper()

	var result map[string]any

	require.NoError(t, json.Unmarshal([]byte(out), &result))

	return result["manifestStatus"]
}

func TestRunE_WithManifest_JSONStatusKept(t *testing.T) {
	tmp := t.TempDir()

	require.NoError(t, os.WriteFile(filepath.Join(tmp, manifest.FileName), []byte("name: mine\n"), 0o600))

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })
	withFakeLive(t, manifestWorkloadDoc, manifestArtifactDoc)

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest", "--workload-id", "68b0c1d2e3f4a5b6c7d8e9f0", "--output-format", "json"})

	out := captureStdout(t, func() { require.NoError(t, cmd.Execute()) })

	assert.Equal(t, manifestKept, manifestStatusOf(t, out))
	assert.NotContains(t, out, "manifestPath")
}

func TestRunE_BareWithManifest_JSONStatusNone(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })
	withFakeFind(t)

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest", "--output-format", "json"})

	out := captureStdout(t, func() { require.NoError(t, cmd.Execute()) })

	assert.Equal(t, manifestNone, manifestStatusOf(t, out))
}

func TestFinishInit_WriteFailureStillPrintsJSON(t *testing.T) {
	testutil.SkipIfWindows(t, "directory permissions")
	testutil.SkipIfRoot(t)

	tmp := t.TempDir()

	// The link is already made by the time finishInit runs; a read-only
	// project root is what makes the manifest write fail.
	require.NoError(t, os.Chmod(tmp, 0o500))
	t.Cleanup(func() { _ = os.Chmod(tmp, 0o700) })

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest", "--output-format", "json"})
	portable := &portableManifest{workloadID: "w", name: "n", content: []byte("name: n\n")}

	var err error

	out := captureStdout(t, func() {
		err = finishInit(cmd, wapi.Target{Dir: tmp}, *fakeLineageArtifact("art-abc-123"), portable, outputformat.OutputFormatJSON)
	})

	require.ErrorContains(t, err, "could not write the manifest")
	assert.Equal(t, manifestFailed, manifestStatusOf(t, out))
}

func TestRunE_WithManifest_NoLineageWarningWhenTheWorkloadStatesNoRepository(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })
	withFakeLive(t, manifestWorkloadDoc, strings.Replace(manifestArtifactDoc, `"artifactRepositoryId": "repo-1",`, "", 1))

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest", "--workload-id", "68b0c1d2e3f4a5b6c7d8e9f0"})

	_, stderr, err := runCapture(t, cmd)
	require.NoError(t, err)

	assert.NotContains(t, stderr, "lineage")
}

func TestRunE_WithManifest_DropsTheSourceEndpoint(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })
	withFakeLive(t, manifestWorkloadDoc, strings.Replace(manifestArtifactDoc,
		`"environmentVars": [`,
		`"environmentVars": [{"name": "DATAROBOT_ENDPOINT", "value": "https://source.example.com/api/v2"},`, 1))

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--with-manifest", "--workload-id", "68b0c1d2e3f4a5b6c7d8e9f0"})

	_, stderr, err := runCapture(t, cmd)
	require.NoError(t, err)

	assert.Contains(t, stderr, "dropped DATAROBOT_ENDPOINT")

	written, err := os.ReadFile(filepath.Join(tmp, manifest.FileName))
	require.NoError(t, err)
	assert.NotContains(t, string(written), "DATAROBOT_ENDPOINT")
	assert.NotContains(t, string(written), "source.example.com")
}

func TestWarnPerInstallBuild(t *testing.T) {
	var generated, image, dockerfile bytes.Buffer

	warnPerInstallBuild(&generated, manifest.Build{Mode: manifest.BuildModeGenerated, ExecutionEnvironmentID: "ee-1"})
	warnPerInstallBuild(&image, manifest.Build{Mode: manifest.BuildModeImage, ImageURI: "registry/x:1"})
	warnPerInstallBuild(&dockerfile, manifest.Build{})

	assert.Contains(t, generated.String(), "execution environment ee-1")
	assert.Contains(t, image.String(), "registry/x:1")
	assert.Empty(t, dockerfile.String())
}

func TestRunE_WithManifest_EnvWritesTheEnvironmentsManifest(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })
	withFakeLive(t, manifestWorkloadDoc, manifestArtifactDoc)

	cmd := newTestCmd(t, tmp, true, []string{
		"art-abc-123", "--env", "staging", "--with-manifest", "--workload-id", "68b0c1d2e3f4a5b6c7d8e9f0",
	})

	_, stderr, err := runCapture(t, cmd)
	require.NoError(t, err)

	assert.FileExists(t, filepath.Join(tmp, ".datarobot.staging.yaml"))
	assert.NoFileExists(t, filepath.Join(tmp, manifest.FileName))
	assert.Contains(t, stderr, "delete "+wapi.Target{Dir: tmp, Env: "staging"}.StateDir()+" first")
}

func TestRunE_Env_NextStepNamesTheEnvironment(t *testing.T) {
	tmp := t.TempDir()

	withFakeArtifact(t, func(id string) (*workload.Artifact, error) { return fakeLineageArtifact(id), nil })

	cmd := newTestCmd(t, tmp, true, []string{"art-abc-123", "--env", "staging"})

	_, stderr, err := runCapture(t, cmd)
	require.NoError(t, err)

	assert.Contains(t, stderr, "dr artifact code sync"+manifest.DirFlag(tmp)+" --env staging")
}
