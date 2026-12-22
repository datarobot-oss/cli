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
	"testing"
)

// credentialEnvVars are the variables that can supply DataRobot credentials,
// select a profile, or point the CLI at a config file. A test that inherits
// any of them from the developer's shell runs against that machine's account
// instead of the state the test built.
var credentialEnvVars = []string{
	"DATAROBOT_ENDPOINT",
	"DATAROBOT_API_ENDPOINT",
	"DATAROBOT_API_TOKEN",
	"DATAROBOT_CLI_PROFILE",
	"DATAROBOT_CLI_CONFIG",
}

// IsolateAmbientState makes a test independent of the machine it runs on. It
// clears every credential and profile variable in credentialEnvVars, and it
// points HOME, USERPROFILE and the XDG config directory at dir, so the config
// file the code under test reads is the one the test writes. Call it first in
// any test or suite setup that reads credentials, profiles, or the config
// directory. Tests that need a credential set it afterwards with t.Setenv.
func IsolateAmbientState(t *testing.T, dir string) {
	t.Helper()

	for _, name := range credentialEnvVars {
		t.Setenv(name, "")
	}

	SetTestHomeDir(t, dir)
}
