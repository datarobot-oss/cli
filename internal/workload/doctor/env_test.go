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

package doctor

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	core "github.com/datarobot/cli/internal/doctor"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func statuses(checks []core.Check) map[string]core.Status {
	out := map[string]core.Status{}

	for _, c := range checks {
		out[c.ID()] = c.Run(context.Background()).Status
	}

	return out
}

// A project linked only in a named environment is healthy for that
// environment and unlinked for the default: each environment is diagnosed
// against its own state.
func TestChecksAreScopedToOneEnvironment(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir, Env: "staging"}, wapi.InitOptions{ArtifactID: "6aee1d34963fff3140df5bb0"}))

	staging := statuses(LocalChecks(wapi.Target{Dir: dir, Env: "staging"}))
	assert.Equal(t, core.StatusOK, staging[CheckIDPresence])
	assert.Equal(t, core.StatusOK, staging[CheckIDConfig])
	assert.Equal(t, core.StatusOK, staging[CheckIDManifest])

	def := statuses(LocalChecks(wapi.Target{Dir: dir}))
	assert.Equal(t, core.StatusFAIL, def[CheckIDPresence], "the default is not linked")
}

// Repairs act on the named environment's state only.
func TestFixIsScopedToOneEnvironment(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir, Env: "staging"}, wapi.InitOptions{ArtifactID: "6aee1d34963fff3140df5bb0"}))
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir}, wapi.InitOptions{ArtifactID: "6aee1d34963fff3140df5bb1"}))

	broken := wapi.Target{Dir: dir, Env: "staging"}.ManifestPath()
	require.NoError(t, os.WriteFile(broken, []byte("{not json"), 0o600))

	RunFix(t.Context(), wapi.Target{Dir: dir, Env: "staging"})

	_, err := wapi.Target{Dir: dir, Env: "staging"}.LoadManifest()
	require.NoError(t, err, "the staging manifest was rebuilt")

	def, err := os.ReadFile(filepath.Join(wapi.Target{Dir: dir}.StateDir(), "manifest.json"))
	require.NoError(t, err)
	assert.Contains(t, string(def), `"files"`, "the default manifest was left as it was")
}

func TestWithEnvScopesTheCommandsARemedyNames(t *testing.T) {
	assert.Equal(t, RemedyConfig, WithEnv(RemedyConfig, ""))
	assert.Equal(t, "dr artifact code doctor --env qa --relink <artifact-id>", WithEnv(RemedyConfig, "qa"))
	assert.Equal(t, "dr artifact code init --env qa <artifact-id>", WithEnv(RemedyPresence, "qa"))
	assert.Equal(t, "dr auth login", WithEnv("dr auth login", "qa"), "other commands are left alone")
}

func TestFixRestoresOnlyTheNamedEnvironmentsRollback(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir, Env: "staging"}, wapi.InitOptions{ArtifactID: "6aee1d34963fff3140df5bb0"}))
	require.NoError(t, wapi.Initialize(wapi.Target{Dir: dir}, wapi.InitOptions{ArtifactID: "6aee1d34963fff3140df5bb1"}))

	defaultBackup := filepath.Join(wapi.Target{Dir: dir}.RollbackDir(), "app.py")
	stagingBackup := filepath.Join(wapi.Target{Dir: dir, Env: "staging"}.RollbackDir(), "app.py")

	for path, contents := range map[string]string{defaultBackup: "default backup", stagingBackup: "staging backup"} {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(contents), 0o600))
	}

	working := filepath.Join(dir, "app.py")
	require.NoError(t, os.WriteFile(working, []byte("drifted"), 0o600))

	RunFix(t.Context(), wapi.Target{Dir: dir, Env: "staging"})

	got, err := os.ReadFile(working)
	require.NoError(t, err)
	assert.Equal(t, "staging backup", string(got))
	assert.NoDirExists(t, wapi.Target{Dir: dir, Env: "staging"}.RollbackDir())
	assert.FileExists(t, defaultBackup)
}
