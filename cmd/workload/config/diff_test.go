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

package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const prodManifest = `workloadId: 6aee1d34963fff3140df5bb0
name: app
importance: low
artifact:
  spec:
    type: service
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            port: 8080
            imageUri: registry/app:v1
            environmentVars:
              - name: LOG_LEVEL
                value: warning
              - name: OPENAI_API_KEY
                value: dr-credential:68f0cccc0000000000000003/apiToken
              - name: DB_PASSWORD
                source: dr-credential
                drCredentialId: 68f0cccc0000000000000004
                key: password
runtime:
  containerGroups:
    - name: default
      replicaCount: 1
`

// sameButForInstallIDs is prodManifest as another install would hold it.
const sameButForInstallIDs = `name: app
importance: low
artifact:
  spec:
    type: service
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            port: 8080
            imageUri: registry/app:v1
            environmentVars:
              - name: LOG_LEVEL
                value: warning
              - name: OPENAI_API_KEY
                value: dr-credential:PLACEHOLDER/apiToken
              - name: DB_PASSWORD
                source: dr-credential
                drCredentialId: 6900dddd0000000000000009
                key: password
runtime:
  containerGroups:
    - name: default
      replicaCount: 1
`

const threeReplicas = `name: app
importance: low
artifact:
  spec:
    type: service
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            port: 8080
            imageUri: registry/app:v1
            environmentVars:
              - name: LOG_LEVEL
                value: warning
              - name: OPENAI_API_KEY
                value: dr-credential:PLACEHOLDER/apiToken
              - name: DB_PASSWORD
                source: dr-credential
                drCredentialId: PLACEHOLDER
                key: password
runtime:
  containerGroups:
    - name: default
      replicaCount: 3
`

func TestCmd_DiffIgnoresTheWorkloadIDAndCredentialIDs(t *testing.T) {
	dir := projectWithManifests(t, map[string]string{
		".datarobot.yaml":         prodManifest,
		".datarobot.staging.yaml": sameButForInstallIDs,
	})

	stdout, stderr, err := runCmd(t, "--dir", dir, "--env", "staging", "--diff", "default")
	require.NoError(t, err)

	assert.Empty(t, stdout.String())
	assert.Contains(t, stderr.String(), "No differences")
}

func TestCmd_DiffShowsWhatTheEnvironmentChanges(t *testing.T) {
	dir := projectWithManifests(t, map[string]string{
		".datarobot.yaml":         prodManifest,
		".datarobot.staging.yaml": threeReplicas,
	})

	stdout, _, err := runCmd(t, "--dir", dir, "--env", "staging", "--diff", "default")
	require.NoError(t, err)

	assert.Equal(t, "--- "+filepath.Join(dir, ".datarobot.yaml")+"\n"+
		"+++ "+filepath.Join(dir, ".datarobot.staging.yaml")+"\n"+
		"- runtime.containerGroups[default].replicaCount: 1\n"+
		"+ runtime.containerGroups[default].replicaCount: 3\n", ansi.Strip(stdout.String()))
}

func TestCmd_DiffHidesEnvironmentVariableValues(t *testing.T) {
	dir := projectWithManifests(t, map[string]string{
		".datarobot.yaml": prodManifest,
		".datarobot.staging.yaml": `name: app
importance: low
artifact:
  spec:
    type: service
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            port: 8080
            imageUri: registry/app:v1
            environmentVars:
              - name: LOG_LEVEL
                value: verbose
              - name: FEATURE_TOKEN
                value: s3cret
runtime:
  containerGroups:
    - name: default
      replicaCount: 1
`,
	})

	stdout, _, err := runCmd(t, "--dir", dir, "--env", "staging", "--diff", "default")
	require.NoError(t, err)

	plain := ansi.Strip(stdout.String())
	assert.Contains(t, plain, "environmentVars[LOG_LEVEL].value: changed")
	assert.Contains(t, plain, "+ artifact.spec.containerGroups[default].containers[primary].environmentVars[FEATURE_TOKEN]: set")
	assert.Contains(t, plain, "- artifact.spec.containerGroups[default].containers[primary].environmentVars[OPENAI_API_KEY]: removed")
	assert.NotContains(t, plain, "verbose")
	assert.NotContains(t, plain, "warning")
	assert.NotContains(t, plain, "s3cret")
}

func TestCmd_DiffTakesAManifestPath(t *testing.T) {
	dir := projectWithManifests(t, map[string]string{
		".datarobot.yaml": prodManifest,
		"other.yaml":      threeReplicas,
	})

	stdout, _, err := runCmd(t, "--dir", dir, "--diff", filepath.Join(dir, "other.yaml"))
	require.NoError(t, err)

	plain := ansi.Strip(stdout.String())
	assert.Contains(t, plain, "--- "+filepath.Join(dir, "other.yaml"))
	assert.Contains(t, plain, "+++ "+filepath.Join(dir, ".datarobot.yaml"))
}

func TestCmd_DiffAsJSON(t *testing.T) {
	dir := projectWithManifests(t, map[string]string{
		".datarobot.yaml":         prodManifest,
		".datarobot.staging.yaml": threeReplicas,
	})

	stdout, _, err := runCmd(t, "--dir", dir, "--env", "staging", "--diff", "default", "--output-format", "json")
	require.NoError(t, err)

	assert.JSONEq(t, `{"diff": {
		"environment": "staging",
		"path": `+quoted(t, filepath.Join(dir, ".datarobot.staging.yaml"))+`,
		"against": `+quoted(t, filepath.Join(dir, ".datarobot.yaml"))+`,
		"changes": [{"block": "runtime", "path": "runtime.containerGroups[default].replicaCount",
			"have": 1, "want": 3, "absent": false}]
	}}`, stdout.String())
}

// variablesMovedToASidecar drops primary's variables and adds a container that
// carries one.
const variablesMovedToASidecar = `name: app
importance: low
artifact:
  spec:
    type: service
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            port: 8080
            imageUri: registry/app:v1
          - name: sidecar
            imageUri: registry/sidecar:v1
            environmentVars:
              - name: FEATURE_TOKEN
                value: s3cret
runtime:
  containerGroups:
    - name: default
      replicaCount: 1
`

func TestCmd_DiffAsJSONCarriesNoEnvironmentVariableValue(t *testing.T) {
	dir := projectWithManifests(t, map[string]string{
		".datarobot.yaml":         prodManifest,
		".datarobot.staging.yaml": variablesMovedToASidecar,
	})

	stdout, _, err := runCmd(t, "--dir", dir, "--env", "staging", "--diff", "default", "--output-format", "json")
	require.NoError(t, err)

	assert.Contains(t, stdout.String(), "FEATURE_TOKEN")
	assert.Contains(t, stdout.String(), `"redacted": true`)
	assert.NotContains(t, stdout.String(), "s3cret")
	assert.NotContains(t, stdout.String(), "warning")
}

func TestCmd_DiffOfMatchingFilesAsJSONHasAnEmptyList(t *testing.T) {
	dir := projectWithManifests(t, map[string]string{".datarobot.yaml": prodManifest})

	stdout, _, err := runCmd(t, "--dir", dir, "--diff", "default", "--output-format", "json")
	require.NoError(t, err)

	assert.Contains(t, stdout.String(), `"changes": []`)
}

func TestCmd_DiffWritesNothing(t *testing.T) {
	dir := projectWithManifests(t, map[string]string{
		".datarobot.yaml":         prodManifest,
		".datarobot.staging.yaml": threeReplicas,
	})

	_, _, err := runCmd(t, "--dir", dir, "--env", "staging", "--diff", "default")
	require.NoError(t, err)

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Len(t, entries, 2)

	after, err := os.ReadFile(filepath.Join(dir, ".datarobot.staging.yaml"))
	require.NoError(t, err)
	assert.Equal(t, threeReplicas, string(after))
}

func TestCmd_DiffNamesTheMissingFile(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{name: "the environment's", args: []string{"--env", "qa", "--diff", "default"}, want: "no .datarobot.qa.yaml in"},
		{name: "the other side's", args: []string{"--diff", "prod"}, want: `--diff "prod": no file of that name and no .datarobot.prod.yaml in`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := projectWithManifests(t, map[string]string{".datarobot.yaml": prodManifest})

			_, _, err := runCmd(t, append([]string{"--dir", dir}, tc.args...)...)

			require.ErrorContains(t, err, tc.want)
		})
	}
}

func TestCmd_DiffRefusesFlagsThatWrite(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{name: "sync-env", args: []string{"--sync-env"}, want: "--sync-env"},
		{name: "copy-from", args: []string{"--copy-from", "default"}, want: "--copy-from"},
		{name: "spec-file", args: []string{"--spec-file", "spec.yaml"}, want: "--spec-file"},
		{name: "skip-env", args: []string{"--skip-env"}, want: "--skip-env"},
		{name: "a setup answer", args: []string{"--name", "x"}, want: "--name"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := projectWithManifests(t, map[string]string{".datarobot.yaml": prodManifest})

			_, _, err := runCmd(t, append([]string{"--dir", dir, "--env", "qa", "--diff", "default"}, tc.args...)...)

			require.ErrorContains(t, err, "--diff only compares")
			require.ErrorContains(t, err, tc.want)
			assert.NoFileExists(t, filepath.Join(dir, ".datarobot.qa.yaml"))
		})
	}
}

func TestCmd_DiffWithoutAValueIsRefused(t *testing.T) {
	dir := projectWithManifests(t, map[string]string{".datarobot.yaml": prodManifest})

	_, _, err := runCmd(t, "--dir", dir, "--diff", "")

	require.ErrorContains(t, err, "--diff needs an environment name or a manifest file")
}

func quoted(t *testing.T, s string) string {
	t.Helper()

	encoded, err := json.Marshal(s)
	require.NoError(t, err)

	return string(encoded)
}
