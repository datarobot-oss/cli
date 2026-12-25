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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const driftBase = `name: app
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
runtime:
  containerGroups:
    - name: default
      replicaCount: 1
      containers:
        - name: primary
          resourceAllocation: {cpu: 0.5, memory: 512MB}
`

// compared is the drift of other from driftBase.
func compared(t *testing.T, other string) []ChangeJSON {
	t.Helper()

	dir := t.TempDir()
	from := filepath.Join(dir, ".datarobot.yaml")
	to := filepath.Join(dir, ".datarobot.qa.yaml")

	require.NoError(t, os.WriteFile(from, []byte(driftBase), 0o600))
	require.NoError(t, os.WriteFile(to, []byte(other), 0o600))

	drift, err := CompareManifests(from, to)
	require.NoError(t, err)

	return drift.Changes()
}

func TestCompareManifests_SameContentInAnotherSpellingIsNoDrift(t *testing.T) {
	cases := []struct {
		name  string
		other string
	}{
		{name: "containers reordered", other: `name: app
artifact:
  spec:
    type: service
    containerGroups:
      - name: default
        containers:
          - name: sidecar
            imageUri: registry/sidecar:v1
          - name: primary
            primary: true
            port: 8080
            imageUri: registry/app:v1
runtime:
  containerGroups:
    - name: default
      replicaCount: 1
      containers:
        - name: primary
          resourceAllocation: {cpu: 0.5, memory: 512MB}
`},
		{name: "type beside the spec, group unnamed, memory in bytes", other: `name: app
artifact:
  type: service
  spec:
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            port: 8080
            imageUri: registry/app:v1
          - name: sidecar
            imageUri: registry/sidecar:v1
runtime:
  containerGroups:
    - replicaCount: 1
      containers:
        - name: primary
          resourceAllocation: {cpu: 0.5, memory: 512000000}
`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Empty(t, compared(t, tc.other))
		})
	}
}

func TestCompareManifests_ContainerOnlyOnOneSideIsRemovedOrAdded(t *testing.T) {
	changes := compared(t, `name: app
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
          - name: proxy
            imageUri: registry/proxy:v1
runtime:
  containerGroups:
    - name: default
      replicaCount: 1
      containers:
        - name: primary
          resourceAllocation: {cpu: 0.5, memory: 512MB}
`)

	require.Len(t, changes, 2)
	assert.Equal(t, "artifact.spec.containerGroups[default].containers[proxy]", changes[0].Path)
	assert.True(t, changes[0].Absent)
	assert.Equal(t, "artifact.spec.containerGroups[default].containers[sidecar]", changes[1].Path)
	assert.True(t, changes[1].Removed)
	assert.Equal(t, "artifact", changes[1].Block)
}

const oneVariable = `name: app
artifact:
  spec:
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            imageUri: registry/app:v1
            environmentVars:
              - name: LOG_LEVEL
                value: warning
`

const emptiedVariables = `name: app
artifact:
  spec:
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            imageUri: registry/app:v1
            environmentVars: []
`

func TestCompareManifests_EmptiedListNamesEachRemovedEntryOnce(t *testing.T) {
	dir := t.TempDir()
	from := filepath.Join(dir, ".datarobot.yaml")
	to := filepath.Join(dir, ".datarobot.qa.yaml")

	require.NoError(t, os.WriteFile(from, []byte(oneVariable), 0o600))
	require.NoError(t, os.WriteFile(to, []byte(emptiedVariables), 0o600))

	drift, err := CompareManifests(from, to)
	require.NoError(t, err)

	changes := drift.Changes()
	require.Len(t, changes, 1)
	assert.Equal(t, "artifact.spec.containerGroups[default].containers[primary].environmentVars[LOG_LEVEL]", changes[0].Path)
	assert.True(t, changes[0].Removed)
}

func TestCompareManifests_MalformedFileIsRefused(t *testing.T) {
	dir := t.TempDir()
	from := filepath.Join(dir, ".datarobot.yaml")
	to := filepath.Join(dir, ".datarobot.qa.yaml")

	require.NoError(t, os.WriteFile(from, []byte(driftBase), 0o600))
	require.NoError(t, os.WriteFile(to, []byte("name: [\n"), 0o600))

	_, err := CompareManifests(from, to)

	require.ErrorContains(t, err, ".datarobot.qa.yaml")
}
