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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const copyableManifest = `workloadId: 6aee1d34963fff3140df5bb0
name: app
importance: LOW
runtime:
  replicas: 2
artifact:
  spec:
    containerGroups: []
`

func projectWithManifests(t *testing.T, files map[string]string) string {
	t.Helper()

	dir := t.TempDir()

	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}

	return dir
}

func TestCopySource_DefaultNamesTheDefaultManifest(t *testing.T) {
	dir := projectWithManifests(t, map[string]string{".datarobot.yaml": copyableManifest})

	got, err := manifestSource("--copy-from", dir, "default")

	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, ".datarobot.yaml"), got)
}

func TestCopySource_AnEnvironmentNameNamesItsManifest(t *testing.T) {
	dir := projectWithManifests(t, map[string]string{".datarobot.staging.yaml": copyableManifest})

	got, err := manifestSource("--copy-from", dir, "staging")

	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, ".datarobot.staging.yaml"), got)
}

func TestCopySource_AnExistingPathIsTakenAsIs(t *testing.T) {
	dir := projectWithManifests(t, map[string]string{"other.yaml": copyableManifest})
	path := filepath.Join(dir, "other.yaml")

	got, err := manifestSource("--copy-from", t.TempDir(), path)

	require.NoError(t, err)
	assert.Equal(t, path, got)
}

func TestCopySource_AMissingEnvironmentNamesTheFileItLookedFor(t *testing.T) {
	_, err := manifestSource("--copy-from", t.TempDir(), "prod")

	assert.ErrorContains(t, err, "no .datarobot.prod.yaml in")
}

func TestCreateEnvironment_NeedsAnEnvironmentName(t *testing.T) {
	_, err := createEnvironment(t.TempDir(), "", "default")

	assert.ErrorContains(t, err, "--copy-from creates an environment, so it needs --env <name>")
}

func TestCreateEnvironment_WritesAnUnboundCopy(t *testing.T) {
	dir := projectWithManifests(t, map[string]string{".datarobot.yaml": copyableManifest})

	dst, err := createEnvironment(dir, "qa", "default")

	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, ".datarobot.qa.yaml"), dst)

	data, err := os.ReadFile(dst)
	require.NoError(t, err)
	assert.NotContains(t, string(data), "6aee1d34963fff3140df5bb0")
}

func TestCreateEnvironment_NeverOverwritesAnExistingEnvironment(t *testing.T) {
	dir := projectWithManifests(t, map[string]string{
		".datarobot.yaml":    copyableManifest,
		".datarobot.qa.yaml": "name: mine\n",
	})

	_, err := createEnvironment(dir, "qa", "default")

	require.Error(t, err)

	data, readErr := os.ReadFile(filepath.Join(dir, ".datarobot.qa.yaml"))
	require.NoError(t, readErr)
	assert.Equal(t, "name: mine\n", string(data))
}
