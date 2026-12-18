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

package manifest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateEnv(t *testing.T) {
	for _, ok := range []string{"", "staging", "prod", "qa-2", "a_b", "0"} {
		require.NoError(t, ValidateEnv(ok), ok)
	}

	for _, bad := range []string{"default", "../x", "A b", "Prod", ".hidden", "-x", "a/b", `a\b`, "a.b", "x y", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} {
		require.Error(t, ValidateEnv(bad), bad)
	}
}

func TestFileNameFor(t *testing.T) {
	assert.Equal(t, ".datarobot.yaml", FileNameFor(""))
	assert.Equal(t, ".datarobot.staging.yaml", FileNameFor("staging"))
}

func TestLocateEnv(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".datarobot.yaml"), []byte("name: a\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".datarobot.staging.yaml"), []byte("name: b\n"), 0o600))

	got, err := LocateEnv(dir, "staging")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, ".datarobot.staging.yaml"), got)

	got, err = Locate(dir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, ".datarobot.yaml"), got)

	_, err = LocateEnv(dir, "prod")
	require.ErrorIs(t, err, ErrNotFound)

	_, err = LocateEnv(dir, "../x")
	assert.Error(t, err)
}

func TestEnvOf(t *testing.T) {
	assert.Empty(t, EnvOf("/p/.datarobot.yaml"))
	assert.Equal(t, "staging", EnvOf("/p/.datarobot.staging.yaml"))
	assert.Empty(t, EnvOf("/p/other.yaml"))
}

func TestCopyEnvironment(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, ".datarobot.yaml")
	dst := filepath.Join(dir, ".datarobot.qa.yaml")

	require.NoError(t, os.WriteFile(src, []byte(`workloadId: 6aee1d34963fff3140df5bb0
name: app
importance: LOW
runtime:
  replicas: 2
artifact:
  spec:
    containerGroups: []
`), 0o600))

	_, err := CopyEnvironment(src, dst)
	require.NoError(t, err)

	copied, err := Load(dst)
	require.NoError(t, err)
	assert.Empty(t, copied.WorkloadID(), "the copy must not share the source's workload")

	original, err := Load(src)
	require.NoError(t, err)
	assert.Equal(t, "6aee1d34963fff3140df5bb0", original.WorkloadID(), "the source is untouched")

	_, err = CopyEnvironment(src, dst)
	require.ErrorIs(t, err, ErrExists, "an existing environment is never overwritten")
}

func TestCopyEnvironment_PutsCredentialReferencesBackToTheirPlaceholder(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, ".datarobot.yaml")
	dst := filepath.Join(dir, ".datarobot.qa.yaml")

	require.NoError(t, os.WriteFile(src, []byte(`workloadId: 6aee1d34963fff3140df5bb0
name: app
importance: LOW
artifact:
  spec:
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            environmentVars:
              - name: API_KEY
                value: dr-credential:66f0aaaa0000000000000001/apiToken
`), 0o600))

	reset, err := CopyEnvironment(src, dst)
	require.NoError(t, err)
	assert.Equal(t, 1, reset)

	copied, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.Contains(t, string(copied), "dr-credential:PLACEHOLDER/apiToken")
	assert.NotContains(t, string(copied), "66f0aaaa0000000000000001")
	assert.NotContains(t, string(copied), "6aee1d34963fff3140df5bb0")

	original, err := os.ReadFile(src)
	require.NoError(t, err)
	assert.Contains(t, string(original), "dr-credential:66f0aaaa0000000000000001/apiToken")
}

func TestCopyEnvironment_RefusedEditLeavesNoCopy(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, ".datarobot.yaml")
	dst := filepath.Join(dir, ".datarobot.qa.yaml")

	require.NoError(t, os.WriteFile(src, []byte(`workloadId: 6aee1d34963fff3140df5bb0
name: app
importance: LOW
runtime:
  replicas: 2
artifact:
  spec:
    containerGroups: []
---
name: second
`), 0o600))

	_, err := CopyEnvironment(src, dst)

	require.Error(t, err)
	assert.NoFileExists(t, dst, "a copy still bound to the source's workload must not be left behind")
}

func TestEnvFlag(t *testing.T) {
	assert.Empty(t, EnvFlag(""))
	assert.Equal(t, " --env staging", EnvFlag("staging"))
}
