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
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/datarobot/cli/internal/drapi"
	"github.com/datarobot/cli/internal/workload"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/datarobot/cli/internal/workload/wizard"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const goneID = "68b0c1d2e3f4a5b6c7d8e9f0"

// goneBinding is a manifest bound to a workload the fixture's install lacks.
const goneBinding = "workloadId: " + goneID + "\n" + unboundImageManifest

// goneWithCredential is goneBinding with a credential reference, which a copy
// cannot carry to another install.
const goneWithCredential = "workloadId: " + goneID + "\n" + unboundCredentialManifest

// goneInstall is an install without the bound workload that takes a new one.
func goneInstall(writtenPath *string) fakes {
	return fakes{
		workloadD: func(string) (workload.Document, error) {
			return nil, &drapi.HTTPError{StatusCode: http.StatusNotFound}
		},
		create: func(any) (*workload.Workload, error) { return running("wl-new"), nil },
		writeID: func(path, _ string) error {
			*writtenPath = path

			return nil
		},
		wait: func(context.Context, string, workload.Serving, time.Duration, time.Duration, func(*workload.Workload)) (*workload.Workload, error) {
			return running("wl-new"), nil
		},
	}
}

func answer(choice MissingChoice, name string) func(string, string) (MissingChoice, string) {
	return func(string, string) (MissingChoice, string) { return choice, name }
}

func readFile(t *testing.T, path string) string {
	t.Helper()

	content, err := os.ReadFile(path)
	require.NoError(t, err)

	return string(content)
}

func TestRun_MissingWorkloadAsksWithTheIDAndTheManifestPath(t *testing.T) {
	var written, askedID, askedPath string

	install(t, goneInstall(&written))

	result, _, err := runIn(t, goneBinding, Options{ChooseMissing: func(id, path string) (MissingChoice, string) {
		askedID, askedPath = id, path

		return MissingReplace, ""
	}})
	require.NoError(t, err)

	assert.Equal(t, goneID, askedID)
	assert.Equal(t, filepath.Join(result.ProjectDir, ".datarobot.yaml"), askedPath)
}

func TestRun_MissingWorkloadReplaceWritesTheNewIDIntoTheSameFile(t *testing.T) {
	var written string

	install(t, goneInstall(&written))

	result, _, err := runIn(t, goneBinding, Options{ChooseMissing: answer(MissingReplace, "")})
	require.NoError(t, err)

	assert.Equal(t, ActionCreated, result.Action)
	assert.Equal(t, filepath.Join(result.ProjectDir, ".datarobot.yaml"), written)
	assert.Empty(t, result.Environment)
}

func TestRun_MissingWorkloadCancelWritesNothing(t *testing.T) {
	var written string

	install(t, goneInstall(&written))

	result, _, err := runIn(t, goneBinding, Options{ChooseMissing: answer(MissingCancel, "")})

	require.ErrorIs(t, err, ErrDeclined)
	assert.Empty(t, written)
	assert.Empty(t, result.WorkloadID)
}

func TestRun_MissingWorkloadNewEnvironmentDeploysIntoTheCopy(t *testing.T) {
	var written string

	install(t, goneInstall(&written))

	result, stderr, err := runIn(t, goneBinding, Options{ChooseMissing: answer(MissingNewEnv, "qa")})
	require.NoError(t, err)

	assert.Equal(t, "qa", result.Environment)
	assert.Equal(t, filepath.Join(result.ProjectDir, ".datarobot.qa.yaml"), written)
	assert.Equal(t, goneBinding, readFile(t, filepath.Join(result.ProjectDir, ".datarobot.yaml")))
	assert.NotContains(t, readFile(t, filepath.Join(result.ProjectDir, ".datarobot.qa.yaml")), goneID)
	assert.Contains(t, stderr, "Created .datarobot.qa.yaml from .datarobot.yaml")
}

func TestRun_MissingWorkloadOfANamedEnvironmentCopiesThatEnvironmentsFile(t *testing.T) {
	var written string

	install(t, goneInstall(&written))

	dir := t.TempDir()
	staging := filepath.Join(dir, ".datarobot.staging.yaml")
	require.NoError(t, os.WriteFile(staging, []byte(goneBinding), 0o600))

	result, err := Run(t.Context(), Options{
		Target:        wapi.Target{Dir: dir, Env: "staging"},
		Stderr:        io.Discard,
		ChooseMissing: answer(MissingNewEnv, "qa"),
	})
	require.NoError(t, err)

	assert.Equal(t, "qa", result.Environment)
	assert.Equal(t, filepath.Join(result.ProjectDir, ".datarobot.qa.yaml"), written)
	assert.Equal(t, goneBinding, readFile(t, staging))
}

func TestRun_MissingWorkloadNewEnvironmentWithCredentialsStops(t *testing.T) {
	var written string

	install(t, goneInstall(&written))

	dir := t.TempDir()
	writeManifest(t, dir, goneWithCredential)

	opts := Options{ChooseMissing: answer(MissingNewEnv, "qa")}
	opts.Target.Dir = dir

	_, err := Run(t.Context(), opts)

	require.ErrorIs(t, err, ErrEnvCreated)
	require.ErrorContains(t, err, "dr workload config --sync-env"+manifest.DirFlag(dir)+" --env qa")
	require.ErrorContains(t, err, "dr workload up"+manifest.DirFlag(dir)+" --env qa")
	assert.Empty(t, written)
	assert.Contains(t, readFile(t, filepath.Join(dir, ".datarobot.qa.yaml")), "dr-credential:PLACEHOLDER/apiToken")
	assert.Equal(t, goneWithCredential, readFile(t, filepath.Join(dir, ".datarobot.yaml")))
}

func TestRun_MissingWorkloadIsAskedAboutBeforeSyncEnvEditsAFile(t *testing.T) {
	var written string

	var syncedEnvs []string

	f := goneInstall(&written)
	f.wizard = func(opts wizard.Options) (wizard.Result, error) {
		syncedEnvs = append(syncedEnvs, opts.Target.Env)

		return wizard.Result{Action: wizard.ActionUnchanged}, nil
	}

	install(t, f)

	_, _, err := runIn(t, goneBinding, Options{SyncEnv: true, ChooseMissing: answer(MissingNewEnv, "qa")})
	require.NoError(t, err)

	assert.Equal(t, []string{"qa"}, syncedEnvs)
}

func TestRun_MissingWorkloadNewEnvironmentNameThatIsTakenIsRefused(t *testing.T) {
	var written string

	install(t, goneInstall(&written))

	dir := t.TempDir()
	writeManifest(t, dir, goneBinding)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".datarobot.qa.yaml"), []byte("name: other\n"), 0o600))

	opts := Options{ChooseMissing: answer(MissingNewEnv, "qa")}
	opts.Target.Dir = dir

	_, err := Run(t.Context(), opts)

	require.ErrorIs(t, err, manifest.ErrExists)
	require.ErrorContains(t, err, "dr workload up"+manifest.DirFlag(dir)+" --env qa")
	assert.Equal(t, "name: other\n", readFile(t, filepath.Join(dir, ".datarobot.qa.yaml")))
	assert.Empty(t, written)
}

func TestRun_MissingWorkloadInvalidEnvironmentNameIsRefused(t *testing.T) {
	cases := []struct {
		name string
		env  string
	}{
		{name: "empty", env: ""},
		{name: "path", env: "../x"},
		{name: "reserved", env: "default"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var written string

			install(t, goneInstall(&written))

			_, _, err := runIn(t, goneBinding, Options{ChooseMissing: answer(MissingNewEnv, tc.env)})

			require.ErrorContains(t, err, "environment name")
			assert.Empty(t, written)
		})
	}
}

func TestRun_DryRunNeverAsksAboutAMissingWorkload(t *testing.T) {
	var written string

	install(t, goneInstall(&written))

	asked := false

	_, _, err := runIn(t, goneBinding, Options{DryRun: true, ChooseMissing: func(string, string) (MissingChoice, string) {
		asked = true

		return MissingCancel, ""
	}})

	require.NoError(t, err)
	assert.False(t, asked)
}

func TestRun_UnboundManifestIsNeverAskedAbout(t *testing.T) {
	var written string

	install(t, goneInstall(&written))

	asked := false

	_, _, err := runIn(t, unboundImageManifest, Options{ChooseMissing: func(string, string) (MissingChoice, string) {
		asked = true

		return MissingCancel, ""
	}})

	require.NoError(t, err)
	assert.False(t, asked)
}

func TestRun_ExistingWorkloadIsNeverAskedAbout(t *testing.T) {
	install(t, fakes{
		workloadD: func(string) (workload.Document, error) { return doc(t, liveWorkloadJSON), nil },
		artifactD: func(string) (workload.Document, error) { return doc(t, liveArtifactJSON), nil },
	})

	asked := false

	result, _, err := runIn(t, "workloadId: "+goneID+"\n"+boundLiveManifest, Options{ChooseMissing: func(string, string) (MissingChoice, string) {
		asked = true

		return MissingCancel, ""
	}})

	require.NoError(t, err)
	assert.Equal(t, ActionUnchanged, result.Action)
	assert.False(t, asked)
}

func TestRun_UnreadableWorkloadStopsWithoutAsking(t *testing.T) {
	install(t, fakes{workloadD: func(string) (workload.Document, error) {
		return nil, &drapi.HTTPError{StatusCode: http.StatusForbidden}
	}})

	asked := false

	_, _, err := runIn(t, goneBinding, Options{ChooseMissing: func(string, string) (MissingChoice, string) {
		asked = true

		return MissingReplace, ""
	}})

	require.ErrorContains(t, err, "cannot read workload "+goneID)
	assert.False(t, asked)
}
