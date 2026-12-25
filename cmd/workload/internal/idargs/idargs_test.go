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

package idargs

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/datarobot/cli/internal/drapi"
	"github.com/datarobot/cli/internal/testutil"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const boundID = "68b0c1d2e3f4a5b6c7d8e9f0"

const boundManifest = `workloadId: ` + boundID + `
name: my-app
artifact:
  name: my-app-artifact
`

// project makes a directory holding a manifest, with the manifest search
// bounded to it so a stray .datarobot.yaml on the real filesystem cannot
// answer for it. t.TempDir() sits outside $HOME, where Locate's stop condition
// would never fire and the walk would run to the root.
func project(t *testing.T, content string) string {
	t.Helper()

	home := t.TempDir()
	testutil.SetTestHomeDir(t, home)

	dir := filepath.Join(home, "proj")
	require.NoError(t, os.MkdirAll(dir, 0o750))

	if content != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, manifest.FileName), []byte(content), 0o600))
	}

	return dir
}

func TestResolve(t *testing.T) {
	t.Run("explicit id wins over a bound manifest", func(t *testing.T) {
		dir := project(t, boundManifest)

		ref, err := resolve([]string{"typed-id"}, dir, "")
		require.NoError(t, err)
		assert.Equal(t, "typed-id", ref.ID)
		assert.False(t, ref.FromManifest())
	})

	t.Run("explicit id needs no manifest at all", func(t *testing.T) {
		// Pins that an explicit id skips the search entirely: a foreign or
		// broken manifest overhead must not fail a command that was told which
		// workload it means.
		ref, err := resolve([]string{"typed-id"}, project(t, ""), "")
		require.NoError(t, err)
		assert.Equal(t, "typed-id", ref.ID)
	})

	t.Run("a blank id is refused, not a fallback", func(t *testing.T) {
		// "" is what an unset shell variable expands to and is the same string
		// as no argument at all, so only arity separates them.
		for _, blank := range []string{"", "   "} {
			_, err := resolve([]string{blank}, project(t, boundManifest), "")
			require.Error(t, err, "id %q", blank)
			assert.Contains(t, err.Error(), "id is empty")
		}
	})

	t.Run("a blank id names the environment's file", func(t *testing.T) {
		_, err := resolve([]string{""}, project(t, boundManifest), "staging")

		require.Error(t, err)
		assert.Contains(t, err.Error(), "omit it to use .datarobot.staging.yaml")
	})

	t.Run("a typed id is trimmed", func(t *testing.T) {
		ref, err := resolve([]string{"  typed-id  "}, project(t, boundManifest), "")
		require.NoError(t, err)
		assert.Equal(t, "typed-id", ref.ID)
	})

	t.Run("reads the manifest in dir", func(t *testing.T) {
		dir := project(t, boundManifest)

		ref, err := resolve(nil, dir, "")
		require.NoError(t, err)
		assert.Equal(t, boundID, ref.ID)
		assert.True(t, ref.FromManifest())
		assert.Equal(t, filepath.Join(dir, manifest.FileName), ref.Path)
	})

	t.Run("reads a manifest in a parent directory", func(t *testing.T) {
		dir := project(t, boundManifest)
		nested := filepath.Join(dir, "svc", "internal")
		require.NoError(t, os.MkdirAll(nested, 0o750))

		ref, err := resolve(nil, nested, "")
		require.NoError(t, err)
		assert.Equal(t, boundID, ref.ID)
	})

	t.Run("no manifest names both remedies", func(t *testing.T) {
		_, err := resolve(nil, project(t, ""), "")
		require.Error(t, err)
		require.ErrorIs(t, err, manifest.ErrNotFound)
		assert.Contains(t, err.Error(), "Pass a workload id")
	})

	t.Run("an unbound manifest says how to bind it, not that the file is missing", func(t *testing.T) {
		_, err := resolve(nil, project(t, "name: my-app\n"), "")
		require.Error(t, err)
		require.NotErrorIs(t, err, manifest.ErrNotFound)
		assert.Contains(t, err.Error(), "specifies no workloadId yet")
		assert.Contains(t, err.Error(), "workloadId: <id>")
		assertNoGatedRemedy(t, err)
	})
}

func TestRefWrap(t *testing.T) {
	notFound := &drapi.HTTPError{StatusCode: http.StatusNotFound, URL: "u"}

	t.Run("names the manifest behind a 404", func(t *testing.T) {
		ref := Ref{ID: boundID, Source: WorkloadIDSourceManifest, Path: "/p/.datarobot.yaml"}

		err := ref.Wrap(notFound)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "/p/.datarobot.yaml")
		assert.Contains(t, err.Error(), "not on this instance")
		assertNoGatedRemedy(t, err)

		// The HTTPError stays in the chain, so a caller can still read the
		// status back off it.
		require.ErrorIs(t, err, notFound)
	})

	t.Run("a 403 does not claim the workload is missing", func(t *testing.T) {
		ref := Ref{ID: boundID, Source: WorkloadIDSourceManifest, Path: "/p/.datarobot.yaml"}

		err := ref.Wrap(&drapi.HTTPError{StatusCode: http.StatusForbidden, URL: "u"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no access")
	})

	t.Run("leaves a typed id alone", func(t *testing.T) {
		ref := Ref{ID: boundID, Source: WorkloadIDSourceExplicit}
		assert.Equal(t, notFound, ref.Wrap(notFound))
	})

	t.Run("passes other errors through", func(t *testing.T) {
		other := errors.New("boom")
		ref := Ref{ID: boundID, Source: WorkloadIDSourceManifest, Path: "/p"}
		assert.Equal(t, other, ref.Wrap(other))
	})
}

// The explicit-id invariant through Resolve rather than resolve: a typed id
// reads no manifest, even when --dir points somewhere that has none.
func TestResolve_TypedIDReadsNoManifest(t *testing.T) {
	empty := t.TempDir()
	testutil.SetTestHomeDir(t, empty)

	cmd := &cobra.Command{Use: "logs"}
	AddDirFlag(cmd)
	require.NoError(t, cmd.Flags().Set("dir", empty))

	ref, err := Resolve(cmd, []string{"typed-id"})
	require.NoError(t, err)
	assert.Equal(t, "typed-id", ref.ID)
	assert.False(t, ref.FromManifest())

	// The same directory has nothing to answer with when there is no id.
	_, err = Resolve(cmd, nil)
	require.ErrorIs(t, err, manifest.ErrNotFound)
}

// A --dir the user typed is checked whether or not an id came with it: a flag
// accepted and discarded is how a typo becomes "why did nothing change".
func TestResolve_ChecksDirEvenWithATypedID(t *testing.T) {
	cmd := &cobra.Command{Use: "logs"}
	AddDirFlag(cmd)
	require.NoError(t, cmd.Flags().Set("dir", filepath.Join(t.TempDir(), "gone")))

	_, err := Resolve(cmd, []string{"typed-id"})
	require.ErrorIs(t, err, manifest.ErrNotADirectory)

	_, err = Resolve(cmd, nil)
	require.ErrorIs(t, err, manifest.ErrNotADirectory)
}

// assertNoGatedRemedy pins the audience of these messages. A .datarobot.yaml
// is committed, so a manifest reaching one of them says a teammate deployed
// from this project, not that the reader can: a remedy naming a command the
// gate withholds dead-ends at "unknown command".
func assertNoGatedRemedy(t *testing.T, err error) {
	t.Helper()

	assert.NotContains(t, err.Error(), "workload up")
	assert.NotContains(t, err.Error(), "workload config")
}

func TestResolveEnv(t *testing.T) {
	dir := project(t, boundManifest)
	staging := filepath.Join(dir, manifest.FileNameFor("staging"))
	require.NoError(t, os.WriteFile(staging, []byte("workloadId: 6aee1d34963fff3140df5bb1\nname: s\n"), 0o600))

	ref, err := resolve(nil, dir, "staging")
	require.NoError(t, err)
	assert.Equal(t, "6aee1d34963fff3140df5bb1", ref.ID)
	assert.Equal(t, staging, ref.Path)

	_, err = resolve(nil, dir, "prod")
	require.ErrorIs(t, err, manifest.ErrNotFound)
}

func TestEnvFlag(t *testing.T) {
	cmd := &cobra.Command{Use: "x"}
	AddEnvFlag(cmd)

	got, err := EnvFlag(cmd)
	require.NoError(t, err)
	assert.Empty(t, got)

	t.Setenv(EnvVarName, "qa")

	got, err = EnvFlag(cmd)
	require.NoError(t, err)
	assert.Equal(t, "qa", got, "the variable selects when no flag is given")

	require.NoError(t, cmd.Flags().Set(EnvFlagName, "prod"))

	got, err = EnvFlag(cmd)
	require.NoError(t, err)
	assert.Equal(t, "prod", got, "the flag wins over the variable")

	require.NoError(t, cmd.Flags().Set(EnvFlagName, "../x"))

	_, err = EnvFlag(cmd)
	require.Error(t, err)
}
