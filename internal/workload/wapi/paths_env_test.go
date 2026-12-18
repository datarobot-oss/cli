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

	assert.Equal(t, Dir(dir), EnvDir(dir, ""))
	assert.Equal(t, filepath.Join(dir, ".datarobot", "workload-envs", "staging"), EnvDir(dir, "staging"))

	require.NoError(t, os.MkdirAll(EnvDir(dir, "staging"), 0o750))

	assert.True(t, ExistsEnv(dir, "staging"))
	assert.False(t, ExistsEnv(dir, "prod"))
	assert.False(t, Exists(dir), "an environment's state must not make the default look linked")

	require.NoError(t, os.MkdirAll(Dir(dir), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(Dir(dir), "config.json"), []byte("{}"), 0o600))

	assert.True(t, Exists(dir))
}

// Two environments in one checkout keep separate links: linking one must not
// show up in the other's config, or a deploy to one would read as up to date
// for the other.
func TestEnvironmentsKeepSeparateState(t *testing.T) {
	dir := t.TempDir()
	art := func(c string) string { return "6aee1d34963fff3140df5b" + c + "0" }

	require.NoError(t, Initialize(dir, InitOptions{ArtifactID: art("a")}))
	require.NoError(t, Initialize(dir, InitOptions{ArtifactID: art("b"), Env: "staging"}))
	require.NoError(t, Initialize(dir, InitOptions{ArtifactID: art("c"), Env: "prod"}))
	require.ErrorIs(t, Initialize(dir, InitOptions{ArtifactID: art("c"), Env: "prod"}), ErrAlreadyLinked)

	for env, want := range map[string]string{"": art("a"), "staging": art("b"), "prod": art("c")} {
		cfg, err := LoadConfigEnv(dir, env)
		require.NoError(t, err)
		assert.Equal(t, want, cfg.ArtifactID, "environment %q", env)
	}
}

func TestDefaultLinksAfterANamedEnvironment(t *testing.T) {
	dir := t.TempDir()

	require.NoError(t, Initialize(dir, InitOptions{ArtifactID: "6aee1d34963fff3140df5bb0", Env: "staging"}))
	require.NoError(t, Initialize(dir, InitOptions{ArtifactID: "6aee1d34963fff3140df5bb1"}))
	require.ErrorIs(t, Initialize(dir, InitOptions{ArtifactID: "6aee1d34963fff3140df5bb1"}), ErrAlreadyLinked)

	cfg, err := LoadConfigEnv(dir, "staging")
	require.NoError(t, err)
	assert.Equal(t, "6aee1d34963fff3140df5bb0", cfg.ArtifactID)
}

func TestLinkingAnEnvironmentCreatesNothingInTheDefaultStateDir(t *testing.T) {
	dir := t.TempDir()

	require.NoError(t, Initialize(dir, InitOptions{ArtifactID: "6aee1d34963fff3140df5bb0", Env: "staging"}))

	assert.NoDirExists(t, Dir(dir))
}

func TestLinkingAnEnvironmentLeavesAnUnmigratedDefaultLinked(t *testing.T) {
	dir := t.TempDir()

	require.NoError(t, Initialize(dir, InitOptions{ArtifactID: "6aee1d34963fff3140df5bb0"}))
	require.NoError(t, os.Rename(Dir(dir), filepath.Join(dir, LegacyDirName)))
	require.NoError(t, os.Remove(filepath.Join(dir, RootDirName)))

	require.NoError(t, Initialize(dir, InitOptions{ArtifactID: "6aee1d34963fff3140df5bb1", Env: "staging"}))
	EnsureMigrated(dir)

	cfg, err := LoadConfig(dir)
	require.NoError(t, err)
	assert.Equal(t, "6aee1d34963fff3140df5bb0", cfg.ArtifactID)
}
