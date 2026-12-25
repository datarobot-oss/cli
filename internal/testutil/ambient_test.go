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

package testutil

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestIsolateAmbientState_ClearsCredentialsAndPointsHomeAtDir pins the
// helper's contract: inherited credential variables are emptied for the test,
// and HOME and USERPROFILE resolve to the directory the test passed in.
func TestIsolateAmbientState_ClearsCredentialsAndPointsHomeAtDir(t *testing.T) {
	// Simulate a developer shell that holds real credentials.
	t.Setenv("DATAROBOT_API_TOKEN", "shell-token")
	t.Setenv("DATAROBOT_ENDPOINT", "https://shell.example.com/api/v2")

	dir := t.TempDir()

	IsolateAmbientState(t, dir)

	for _, name := range credentialEnvVars {
		assert.Empty(t, os.Getenv(name), "%s must be cleared", name)
	}

	assert.Equal(t, dir, os.Getenv("HOME"))
	assert.Equal(t, dir, os.Getenv("USERPROFILE"))
}
