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

package dotenv

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/datarobot/cli/internal/cli"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/workload/envflag"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDotenvPath(t *testing.T) {
	t.Run("default environment is .env", func(t *testing.T) {
		dir := t.TempDir()

		got, err := dotenvPath(dir, "", true)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, ".env"), got)
		assert.NoFileExists(t, got, "resolving never creates the default file")
	})

	t.Run("a read falls back to the shared file and creates nothing", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1\n"), 0o600))

		got, err := dotenvPath(dir, "prod", false)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, ".env"), got)
		assert.NoFileExists(t, filepath.Join(dir, ".env.prod"))
	})

	t.Run("a write seeds the named file and leaves the shared one alone", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1\n"), 0o600))

		got, err := dotenvPath(dir, "prod", true)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, ".env.prod"), got)

		seeded, err := os.ReadFile(got)
		require.NoError(t, err)
		assert.Equal(t, "A=1\n", string(seeded))

		require.NoError(t, os.WriteFile(got, []byte("A=2\n"), 0o600))

		shared, err := os.ReadFile(filepath.Join(dir, ".env"))
		require.NoError(t, err)
		assert.Equal(t, "A=1\n", string(shared))

		again, err := dotenvPath(dir, "prod", true)
		require.NoError(t, err)

		kept, err := os.ReadFile(again)
		require.NoError(t, err)
		assert.Equal(t, "A=2\n", string(kept), "an existing named file is never re-seeded")
	})

	t.Run("a write seeds the named file with the mode of the shared one", func(t *testing.T) {
		dir := t.TempDir()
		shared := filepath.Join(dir, ".env")
		require.NoError(t, os.WriteFile(shared, []byte("A=1\n"), 0o600))
		require.NoError(t, os.Chmod(shared, 0o600))

		got, err := dotenvPath(dir, "prod", true)
		require.NoError(t, err)

		sharedInfo, err := os.Stat(shared)
		require.NoError(t, err)

		seededInfo, err := os.Stat(got)
		require.NoError(t, err)

		assert.Equal(t, sharedInfo.Mode().Perm(), seededInfo.Mode().Perm())
	})

	t.Run("a write with neither file returns the named path and creates nothing", func(t *testing.T) {
		dir := t.TempDir()

		got, err := dotenvPath(dir, "prod", true)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, ".env.prod"), got)
		assert.NoFileExists(t, got)
	})

	t.Run("a write that cannot create the named file names it in the error", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1\n"), 0o600))
		require.NoError(t, os.Mkdir(filepath.Join(dir, ".env.prod"), 0o755))

		_, err := dotenvPath(dir, "prod", true)

		require.ErrorContains(t, err, "cannot create")
		assert.ErrorContains(t, err, ".env.prod")
	})

	t.Run("the named file wins over the shared one", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.qa"), []byte("A=9\n"), 0o600))

		got, err := dotenvPath(dir, "qa", false)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, ".env.qa"), got)
	})
}

const requiredVars = "DATAROBOT_ENDPOINT=https://example.test/api/v2\nDATAROBOT_API_TOKEN=test-token\n"

func repoWithValidEnvAndInvalidEnvProd(t *testing.T) string {
	t.Helper()

	repoDir := setupTestRepo(t)
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, ".env"), []byte(requiredVars), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(repoDir, ".env.prod"), []byte("A=1\n"), 0o600))
	t.Chdir(repoDir)

	return repoDir
}

func newEnvCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "x"}
	envflag.Add(cmd)

	return cmd
}

func TestValidate_ReadsTheNamedFileWhenTheFlagNamesIt(t *testing.T) {
	viperx.Reset()
	repoWithValidEnvAndInvalidEnvProd(t)

	cmd := newEnvCmd()
	require.NoError(t, cmd.Flags().Set(envflag.FlagName, "prod"))

	assert.ErrorIs(t, ValidateCmd.RunE(cmd, nil), cli.ErrSilent, ".env.prod lacks the required variables")
}

func TestValidate_IgnoresTheWorkloadEnvironmentVariable(t *testing.T) {
	viperx.Reset()
	repoWithValidEnvAndInvalidEnvProd(t)

	cmd := newEnvCmd()

	t.Setenv(envflag.VarName, "prod")

	require.NoError(t, ValidateCmd.RunE(cmd, nil), ".env is valid, and the variable must not select .env.prod")
}

func TestDotenvCmd_RefusesAnInvalidEnvAndCreatesNothing(t *testing.T) {
	viperx.Reset()

	repoDir := repoWithValidEnvAndInvalidEnvProd(t)

	root := Cmd()
	root.SetArgs([]string{"validate", "--env", "../x"})

	require.ErrorContains(t, root.Execute(), `invalid environment name "../x"`)

	entries, err := filepath.Glob(filepath.Join(repoDir, ".env*"))
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{filepath.Join(repoDir, ".env"), filepath.Join(repoDir, ".env.prod")}, entries)
}

func TestSetupAndUpdate_RefuseAnInvalidEnvBeforeAuthenticating(t *testing.T) {
	for _, command := range []*cobra.Command{SetupCmd, UpdateCmd} {
		t.Run(command.Name(), func(t *testing.T) {
			viperx.Reset()
			t.Setenv("DATAROBOT_ENDPOINT", "http://127.0.0.1:1")
			t.Setenv("DATAROBOT_API_TOKEN", "test-token")

			cmd := newEnvCmd()
			require.NoError(t, cmd.Flags().Set(envflag.FlagName, "../x"))

			assert.ErrorContains(t, command.PreRunE(cmd, nil), `invalid environment name "../x"`)
		})
	}
}

func TestDotenvPathForEdit(t *testing.T) {
	t.Run("a seed that is still unchanged is removed again", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1\n"), 0o600))

		got, discard, err := dotenvPathForEdit(dir, "prod")
		require.NoError(t, err)
		require.FileExists(t, got)

		discard()

		assert.NoFileExists(t, got)
	})

	t.Run("a seed that was edited is kept", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1\n"), 0o600))

		got, discard, err := dotenvPathForEdit(dir, "prod")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(got, []byte("A=2\n"), 0o600))

		discard()

		assert.FileExists(t, got)
	})

	t.Run("a named file that already existed is never removed", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.prod"), []byte("A=1\n"), 0o600))

		got, discard, err := dotenvPathForEdit(dir, "prod")
		require.NoError(t, err)

		discard()

		assert.FileExists(t, got)
	})

	t.Run("the default environment is .env and is never removed", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1\n"), 0o600))

		got, discard, err := dotenvPathForEdit(dir, "")
		require.NoError(t, err)

		discard()

		assert.Equal(t, filepath.Join(dir, ".env"), got)
		assert.FileExists(t, got)
	})
}
