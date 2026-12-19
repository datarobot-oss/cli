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
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/datarobot/cli/internal/workload"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/datarobot/cli/internal/workload/wizard"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stagingFile is the manifest `--env staging` reads. A message that names the
// default file instead sends the reader to a file this run never opened.
const stagingFile = ".datarobot.staging.yaml"

func TestManifestFile_NamesTheEnvironmentsFile(t *testing.T) {
	assert.Equal(t, ".datarobot.yaml", Loaded{}.manifestFile())
	assert.Equal(t, stagingFile, Loaded{Target: wapi.Target{Env: "staging"}}.manifestFile())
	assert.Equal(t, ".datarobot.yaml", Plan{}.manifestFile())
	assert.Equal(t, stagingFile, Plan{ManifestFile: stagingFile}.manifestFile())
}

func TestIncompatibleBound_NamesTheEnvironmentsFile(t *testing.T) {
	plan := Plan{BoundArtifactID: "art-bound", ManifestFile: stagingFile}
	live := Live{WorkloadID: "wl-1", ArtifactID: "art-live", RepositoryID: "repo-a"}

	t.Run("another repository", func(t *testing.T) {
		force(t, &getArtifactFn, func(id string) (*workload.Artifact, error) {
			return &workload.Artifact{ID: id, ArtifactRepositoryID: "repo-b"}, nil
		})

		p := plan
		require.NoError(t, incompatibleBound(live, &p))

		assert.Contains(t, p.Incompatible, "Point artifactId in "+stagingFile+" at one")
	})

	t.Run("a locked version over a draft workload", func(t *testing.T) {
		force(t, &getArtifactFn, func(id string) (*workload.Artifact, error) {
			return &workload.Artifact{ID: id, Status: workload.ArtifactStatusLocked, ArtifactRepositoryID: "repo-a"}, nil
		})

		p := plan
		require.NoError(t, incompatibleBound(live, &p))

		assert.Contains(t, p.Incompatible, "or point artifactId in "+stagingFile+" at a draft")
	})

	t.Run("an unreadable artifact", func(t *testing.T) {
		force(t, &getArtifactFn, func(string) (*workload.Artifact, error) { return nil, errors.New("boom") })

		p := plan
		err := incompatibleBound(live, &p)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "which "+stagingFile+" names")
	})
}

func TestErroredRemedy_NamesTheEnvironmentsFile(t *testing.T) {
	plan := Plan{ManifestFile: stagingFile}

	assert.Contains(t, erroredRemedy(plan, ""), "the artifact "+stagingFile+" names")

	plan.Code.Applies = true

	assert.Contains(t, erroredRemedy(plan, ""), "change the code or "+stagingFile+" and deploy again")
}

func TestDeleteRemedy_NamesTheFileWhoseBindingItClears(t *testing.T) {
	assert.Contains(t, deleteRemedy("wl-1", " --env staging", stagingFile),
		"which also clears the binding in "+stagingFile)
	assert.NotContains(t, deleteRemedy("wl-1", " --env staging", ""), "binding")
}

func TestDeployable_RefusalsNameTheBindingFileOfTheEnvironment(t *testing.T) {
	cases := map[string]State{"terminated": StateTerminated, "errored": StateErrored}

	for name, state := range cases {
		t.Run(name, func(t *testing.T) {
			live := Live{Live: manifest.Live{WorkloadID: "68b0c1d2e3f4a5b6c7d8e9f0"}, State: state}

			err := deployable(live, Plan{ManifestFile: stagingFile}, "my-app", " --env staging")

			require.Error(t, err)
			assert.Contains(t, err.Error(), "which also clears the binding in "+stagingFile)
		})
	}
}

func TestCreateDetail_NamesTheEnvironmentsFile(t *testing.T) {
	detail := createDetail(Summary{Name: "api"}, Plan{PriorWorkloadID: "wl-1", ManifestFile: stagingFile})

	assert.Contains(t, detail, "api will be created: "+stagingFile+" is bound to wl-1")
}

func TestLoad_SpecFileRefusalNamesTheEnvironmentsFile(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(manifest.PathFor(dir, "staging"), []byte(unboundImageManifest), 0o600))

	_, err := load(Options{Target: wapi.Target{Dir: dir, Env: "staging"}, NonInteractive: true, SpecFile: "spec.yaml"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "this project already has "+stagingFile)
}

func TestReportEnvEdit_NamesTheEnvironmentsFile(t *testing.T) {
	cases := map[string]bool{"a run": false, "a dry run": true}

	for name, dryRun := range cases {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer

			opts := Options{Target: wapi.Target{Env: "staging"}, DryRun: dryRun, Stderr: &out}
			opts.reportEnvEdit(wizard.Result{EnvNamesRemoved: 1})

			assert.Contains(t, out.String(), stagingFile)
			assert.NotContains(t, out.String(), ".datarobot.yaml")
		})
	}
}

func TestWithUseCase_ConflictNamesTheEnvironmentsFile(t *testing.T) {
	loaded, err := LoadRendered([]byte("useCaseId: "+useCaseB+"\n"+unboundImageManifest),
		t.TempDir()+"/"+stagingFile)
	require.NoError(t, err)

	_, _, err = withUseCase(loaded, useCaseA)

	require.Error(t, err)
	assert.Contains(t, err.Error(), stagingFile+" already sets useCaseId to "+useCaseB)
}

func TestManifestUseCase_InvalidValueNamesTheFile(t *testing.T) {
	_, err := manifestUseCase(json.RawMessage(`{"useCaseId": "not-an-id"}`), stagingFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid useCaseId in "+stagingFile+":")

	_, err = manifestUseCase(json.RawMessage(`{"useCaseId": 5}`), stagingFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid useCaseId in "+stagingFile+": it must be a string")
}

func TestEnclaveRefusal_NamesTheFileToEdit(t *testing.T) {
	err := enclaveRefusal(errors.New("nothing was deployed: "+enclaveTargetingRequired), stagingFile)

	assert.ErrorContains(t, err, "availability in "+stagingFile+" to let DataRobot pick one")
}

func TestDiscardCopy_NamesTheEnvironmentsFile(t *testing.T) {
	made := version{ID: "art-2"}
	cause := errors.New("spec rejected")

	t.Run("the copy is taken back", func(t *testing.T) {
		force(t, &deleteArtifactFn, func(string) error { return nil })

		_, err := discardCopy(made, "art-1", stagingFile, cause)

		assert.ErrorContains(t, err, "could not be made to match "+stagingFile)
	})

	t.Run("the copy is left behind", func(t *testing.T) {
		force(t, &deleteArtifactFn, func(string) error { return errors.New("gone wrong") })

		_, err := discardCopy(made, "art-1", stagingFile, cause)

		assert.ErrorContains(t, err, "could not be made to match "+stagingFile+", and could not be removed")
	})
}
