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

package up

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// boundSpec is boundManifest without its credential reference, so a copy of it
// has nothing left to finish and the run can carry on in the new environment.
var boundSpec = strings.Replace(boundManifest,
	"              - name: OPENAI_API_KEY\n                value: dr-credential:68f0cccc0000000000000003/apiToken\n", "", 1)

func missingFixture(t *testing.T) (Loaded, Live, string) {
	return missingFixtureWith(t, boundSpec)
}

func missingFixtureWith(t *testing.T, spec string) (Loaded, Live, string) {
	t.Helper()

	dir := t.TempDir()
	path := filepath.Join(dir, manifest.FileName)
	require.NoError(t, os.WriteFile(path, []byte(spec), 0o600))

	loaded, err := Load(dir)
	require.NoError(t, err)

	return loaded, Live{State: StateMissing, Live: manifest.Live{WorkloadID: "68b0aaaa0000000000000001"}}, dir
}

func chooser(choice MissingChoice, name string, asked *int) func(string, string) (MissingChoice, string, error) {
	return func(string, string) (MissingChoice, string, error) {
		*asked++

		return choice, name, nil
	}
}

func TestResolveMissingNeverAsksWithoutAPersonOrOnAPreview(t *testing.T) {
	loaded, live, _ := missingFixture(t)
	asked := 0

	for name, opts := range map[string]Options{
		"no chooser": {},
		"dry run":    {DryRun: true, ChooseMissing: chooser(MissingCancel, "", &asked)},
	} {
		got, gotLive, err := resolveMissing(t.Context(), loaded, live, opts, &Result{})
		require.NoError(t, err, name)
		assert.Equal(t, loaded.Path, got.Path, name)
		assert.Equal(t, StateMissing, gotLive.State, name)
	}

	assert.Zero(t, asked)
}

func TestResolveMissingCancelWritesNothing(t *testing.T) {
	loaded, live, dir := missingFixture(t)
	asked := 0

	_, _, err := resolveMissing(t.Context(), loaded, live, Options{ChooseMissing: chooser(MissingCancel, "", &asked)}, &Result{})
	require.ErrorIs(t, err, ErrDeclined)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 1)
	assert.Equal(t, 1, asked)
}

func TestResolveMissingReplaceKeepsTheFile(t *testing.T) {
	loaded, live, _ := missingFixture(t)
	asked := 0

	got, gotLive, err := resolveMissing(t.Context(), loaded, live,
		Options{ChooseMissing: chooser(MissingReplace, "", &asked)}, &Result{})
	require.NoError(t, err)
	assert.Equal(t, loaded.Path, got.Path)
	assert.Equal(t, StateMissing, gotLive.State, "the run goes on to recreate")
}

func TestResolveMissingNewEnvLeavesTheOriginalBound(t *testing.T) {
	loaded, live, dir := missingFixture(t)
	asked := 0
	early := Result{WorkloadID: live.WorkloadID}

	got, gotLive, err := resolveMissing(t.Context(), loaded, live,
		Options{ChooseMissing: chooser(MissingNewEnv, "other", &asked)}, &early)
	require.NoError(t, err)

	assert.Equal(t, "other", got.Environment)
	assert.Equal(t, filepath.Join(dir, ".datarobot.other.yaml"), got.Path)
	assert.Equal(t, StateUnbound, gotLive.State)
	assert.Empty(t, early.WorkloadID)

	original, err := os.ReadFile(loaded.Path)
	require.NoError(t, err)
	assert.Equal(t, boundSpec, string(original), "the original file is byte-identical")
}

func TestResolveMissingRefusesABadOrTakenName(t *testing.T) {
	loaded, live, dir := missingFixture(t)
	asked := 0

	_, _, err := resolveMissing(t.Context(), loaded, live, Options{ChooseMissing: chooser(MissingNewEnv, "../x", &asked)}, &Result{})
	require.Error(t, err)

	require.NoError(t, os.WriteFile(filepath.Join(dir, ".datarobot.taken.yaml"), []byte(boundSpec), 0o600))

	_, _, err = resolveMissing(t.Context(), loaded, live, Options{ChooseMissing: chooser(MissingNewEnv, "taken", &asked)}, &Result{})
	require.ErrorIs(t, err, manifest.ErrExists)
}

func TestResolveMissingNewEnvWithCredentialsStopsAndSaysWhatIsNext(t *testing.T) {
	loaded, live, dir := missingFixtureWith(t, boundManifest)
	asked := 0

	_, _, err := resolveMissing(t.Context(), loaded, live, Options{ChooseMissing: chooser(MissingNewEnv, "other", &asked)}, &Result{})
	require.ErrorIs(t, err, ErrEnvCreated)
	assert.Contains(t, err.Error(), "dr workload config --env other --sync-env")

	assert.FileExists(t, filepath.Join(dir, ".datarobot.other.yaml"))

	original, readErr := os.ReadFile(loaded.Path)
	require.NoError(t, readErr)
	assert.Equal(t, boundManifest, string(original))
}
