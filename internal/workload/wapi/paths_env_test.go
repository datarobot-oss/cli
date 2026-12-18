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

package wapi

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEnvStateDoesNotLinkDefault(t *testing.T) {
	dir := t.TempDir()

	assert.Equal(t, Target{Dir: dir}.StateDir(), Target{Dir: dir, Env: ""}.StateDir())
	assert.Equal(t, filepath.Join(dir, ".datarobot", "workload-envs", "staging"), Target{Dir: dir, Env: "staging"}.StateDir())

	require.NoError(t, os.MkdirAll(Target{Dir: dir, Env: "staging"}.StateDir(), 0o750))

	assert.True(t, Target{Dir: dir, Env: "staging"}.Exists())
	assert.False(t, Target{Dir: dir, Env: "prod"}.Exists())
	assert.False(t, Target{Dir: dir}.Exists(), "an environment's state must not make the default look linked")

	require.NoError(t, os.MkdirAll(Target{Dir: dir}.StateDir(), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(Target{Dir: dir}.StateDir(), "config.json"), []byte("{}"), 0o600))

	assert.True(t, Target{Dir: dir}.Exists())
}

// Two environments in one checkout keep separate links: linking one must not
// show up in the other's config, or a deploy to one would read as up to date
// for the other.
func TestEnvironmentsKeepSeparateState(t *testing.T) {
	dir := t.TempDir()
	art := func(c string) string { return "6aee1d34963fff3140df5b" + c + "0" }

	require.NoError(t, Initialize(Target{Dir: dir}, InitOptions{ArtifactID: art("a")}))
	require.NoError(t, Initialize(Target{Dir: dir, Env: "staging"}, InitOptions{ArtifactID: art("b")}))
	require.NoError(t, Initialize(Target{Dir: dir, Env: "prod"}, InitOptions{ArtifactID: art("c")}))
	require.ErrorIs(t, Initialize(Target{Dir: dir, Env: "prod"}, InitOptions{ArtifactID: art("c")}), ErrAlreadyLinked)

	for env, want := range map[string]string{"": art("a"), "staging": art("b"), "prod": art("c")} {
		cfg, err := Target{Dir: dir, Env: env}.LoadConfig()
		require.NoError(t, err)
		assert.Equal(t, want, cfg.ArtifactID, "environment %q", env)
	}
}

func TestDefaultLinksAfterANamedEnvironment(t *testing.T) {
	dir := t.TempDir()

	require.NoError(t, Initialize(Target{Dir: dir, Env: "staging"}, InitOptions{ArtifactID: "6aee1d34963fff3140df5bb0"}))
	require.NoError(t, Initialize(Target{Dir: dir}, InitOptions{ArtifactID: "6aee1d34963fff3140df5bb1"}))
	require.ErrorIs(t, Initialize(Target{Dir: dir}, InitOptions{ArtifactID: "6aee1d34963fff3140df5bb1"}), ErrAlreadyLinked)

	cfg, err := Target{Dir: dir, Env: "staging"}.LoadConfig()
	require.NoError(t, err)
	assert.Equal(t, "6aee1d34963fff3140df5bb0", cfg.ArtifactID)
}

func TestLinkingAnEnvironmentCreatesNothingInTheDefaultStateDir(t *testing.T) {
	dir := t.TempDir()

	require.NoError(t, Initialize(Target{Dir: dir, Env: "staging"}, InitOptions{ArtifactID: "6aee1d34963fff3140df5bb0"}))

	assert.NoDirExists(t, Target{Dir: dir}.StateDir())
}

func TestLinkingAnEnvironmentLeavesAnUnmigratedDefaultLinked(t *testing.T) {
	dir := t.TempDir()

	require.NoError(t, Initialize(Target{Dir: dir}, InitOptions{ArtifactID: "6aee1d34963fff3140df5bb0"}))
	require.NoError(t, os.Rename(Target{Dir: dir}.StateDir(), filepath.Join(dir, LegacyDirName)))
	require.NoError(t, os.Remove(filepath.Join(dir, RootDirName)))

	require.NoError(t, Initialize(Target{Dir: dir, Env: "staging"}, InitOptions{ArtifactID: "6aee1d34963fff3140df5bb1"}))
	EnsureMigrated(dir)

	cfg, err := Target{Dir: dir}.LoadConfig()
	require.NoError(t, err)
	assert.Equal(t, "6aee1d34963fff3140df5bb0", cfg.ArtifactID)
}
