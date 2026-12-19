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

package envbuilder

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

var testYamlFile1 = `
root:
  - env: PULUMI_CONFIG_PASSPHRASE
    type: string
    default: "123"
    optional: true
    help: "The passphrase used to encrypt and decrypt the private key. This value is required if you're not using pulumi cloud."
  - env: DATAROBOT_DEFAULT_USE_CASE
    type: string
    default:
    optional: true
    help: "The default use case for this application. If not set, a new use case will be created automatically"
`

var testYamlFile2 = `
root:
  - env: INFRA_ENABLE_LLM
    type: string
    optional: true
    help: "Select the type of LLM integration to enable."
    options:
      - name: "External LLM"
        value: "blueprint_with_external_llm.py"
      - name: "LLM Gateway"
        value: "blueprint_with_llm_gateway.py"
      - name: "DataRobot Deployed LLM"
        value: "deployed_llm.py"
        requires: deployed_llm
      - name: "Registered Model with an LLM Blueprint"
        value: "registered_model.py"
        requires: registered_model
  - env: DUPLICATE
    type: string
    optional: true
    help: "Duplicate root."

deployed_llm:
  - env: TEXTGEN_DEPLOYMENT_ID
    type: string
    optional: false
    help: "The deployment ID of the DataRobot Deployed LLM to use."
  - env: DUPLICATE
    type: string
    optional: true
    help: "Duplicate deployed_llm."

registered_model:
  - env: TEXTGEN_REGISTERED_MODEL_ID
    type: string
    optional: false
    help: "The ID of the registered model with an LLM blueprint to use."
  - env: DATAROBOT_TIMEOUT_MINUTES
    type: number
    default: "30"
    optional: true
    help: "The timeout in minutes for DataRobot operations. Default is 30 minutes."
  - env: DUPLICATE
    type: string
    optional: true
    help: "Duplicate registered_model."
`

func TestDiscoverTestSuite(t *testing.T) {
	suite.Run(t, new(DiscoverTestSuite))
}

type DiscoverTestSuite struct {
	suite.Suite
	tempDir string
}

func (suite *DiscoverTestSuite) SetupTest() {
	dir, _ := os.MkdirTemp("", "a_template_repo")
	datarobotDir := filepath.Join(dir, ".datarobot")

	err := os.MkdirAll(datarobotDir, os.ModePerm)
	if err != nil {
		suite.T().Errorf("Failed to create .datarobot directory: %v", err)
	}

	file1, err := os.OpenFile(filepath.Join(datarobotDir, "parakeet.yaml"), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		suite.T().Errorf("Failed to create test YAML file one: %v", err)
	}

	defer file1.Close()

	_, err = file1.WriteString(testYamlFile1)
	if err != nil {
		suite.T().Errorf("Failed to write to test YAML file one: %v", err)
	}

	file2, err := os.OpenFile(filepath.Join(datarobotDir, "another_parakeet.yaml"), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		suite.T().Errorf("Failed to create test YAML file two: %v", err)
	}

	defer file2.Close()

	_, err = file2.WriteString(testYamlFile2)
	if err != nil {
		suite.T().Errorf("Failed to write to test YAML file two: %v", err)
	}

	suite.tempDir = dir
}

func (suite *DiscoverTestSuite) TestDiscoverFindsFiles() {
	foundPaths, err := Discover(suite.tempDir, 5)
	suite.Require().NoError(err)

	suite.Len(foundPaths, 2, "Expected to find 2 YAML files")
	suite.Contains(foundPaths, filepath.Join(suite.tempDir, ".datarobot", "parakeet.yaml"))
	suite.Contains(foundPaths, filepath.Join(suite.tempDir, ".datarobot", "another_parakeet.yaml"))
}

func (suite *DiscoverTestSuite) TestDiscoverFindsNestedFiles() {
	parakeetDir := filepath.Join(suite.tempDir, ".datarobot", "parakeet")

	err := os.MkdirAll(parakeetDir, os.ModePerm)
	if err != nil {
		suite.T().Errorf("Failed to create nested .datarobot directory: %v", err)
	}

	file3, err := os.OpenFile(filepath.Join(parakeetDir, "yet_another_parakeet.yml"), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		suite.T().Errorf("Failed to create test YAML file three: %v", err)
	}

	defer file3.Close()

	_, err = file3.WriteString(testYamlFile1)
	if err != nil {
		suite.T().Errorf("Failed to write to test YAML file three: %v", err)
	}

	defer os.RemoveAll(parakeetDir)

	foundPaths, err := Discover(suite.tempDir, 5)
	suite.Require().NoError(err)

	suite.Len(foundPaths, 3, "Expected to find 3 YAML files")
	suite.Contains(foundPaths, filepath.Join(suite.tempDir, ".datarobot", "parakeet.yaml"))
	suite.Contains(foundPaths, filepath.Join(suite.tempDir, ".datarobot", "another_parakeet.yaml"))
	suite.Contains(foundPaths, filepath.Join(suite.tempDir, ".datarobot", "parakeet", "yet_another_parakeet.yml"))
}

// Non-prompt YAML files (copier answers, versions.yaml, etc.) are now filtered
// at parse time via shape detection in filePrompts rather than during Discover.
// See TestFilePromptsSkipsNonPromptShapedYaml for the current contract.
func (suite *DiscoverTestSuite) TestFilePromptsSkipsNonPromptShapedYaml() {
	cases := map[string]string{
		"copier_answers.yaml": "_commit: v1.2.3\n_src_path: https://example.com\n",
		"versions.yaml":       "dr:\n  name: DataRobot CLI\n  minimum-version: 0.2.55\n",
		"answers.yml":         "some_key: some_value\nother_key: 42\n",
	}

	for name, content := range cases {
		path := filepath.Join(suite.tempDir, name)

		suite.Require().NoError(os.WriteFile(path, []byte(content), 0o600))

		prompts, err := filePrompts(path)
		suite.Require().NoError(err, "non-prompt yaml %s should not surface an error", name)
		suite.Nil(prompts, "non-prompt yaml %s should yield no prompts", name)
	}
}

func TestDepth(t *testing.T) {
	tests := []struct {
		name     string
		path     string
		expected int
	}{
		{
			name:     "current directory",
			path:     ".",
			expected: 0,
		},
		{
			name:     "single level",
			path:     "dir",
			expected: 1,
		},
		{
			name:     "two levels",
			path:     "dir/subdir",
			expected: 2,
		},
		{
			name:     "three levels",
			path:     "dir/subdir/nested",
			expected: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := depth(tt.path)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// Component discovery walks .datarobot for YAML, and the workload state
// directory now lives there too. Nothing it writes is YAML today, so nothing is
// picked up; this pins that, because a state file that ever arrives as YAML
// would silently register the CLI's own bookkeeping as a template component.
func TestDiscoverIgnoresWorkloadState(t *testing.T) {
	root := t.TempDir()
	drDir := filepath.Join(root, wapi.RootDirName)

	require.NoError(t, os.MkdirAll(drDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(drDir, "component.yaml"), []byte(testYamlFile1), 0o600))

	// A linked project's state, including a checkout snapshot of user source
	// that may well contain YAML of its own.
	stateDir := wapi.Target{Dir: root}.StateDir()
	checkout := filepath.Join(wapi.Target{Dir: root}.CheckoutDir("66f0000000000000000000aa"), "config")

	require.NoError(t, os.MkdirAll(checkout, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(stateDir, "config.json"), []byte(`{"artifactId":"art-1"}`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(checkout, "values.yaml"), []byte(testYamlFile2), 0o600))

	found, err := Discover(root, 5)
	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join(drDir, "component.yaml")}, found)
}
