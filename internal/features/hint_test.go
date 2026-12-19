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

package features

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
)

func TestRecordFiltered_MatchesNameAndAliasesCaseInsensitively(t *testing.T) {
	parent := &cobra.Command{Use: "dr"}
	child := &cobra.Command{Use: "enclave", Aliases: []string{"outposts"}}

	RecordFiltered(parent, child, GateEnclave)

	for _, token := range []string{"enclave", "Enclave", "outposts"} {
		gate, ok := FilteredGate(parent, token)

		assert.True(t, ok, token)
		assert.Equal(t, GateEnclave, gate, token)
	}

	_, ok := FilteredGate(parent, "pipeline")

	assert.False(t, ok)
	assert.False(t, parent.HasSubCommands(), "recording must not add the child to the tree")
}

func TestFilteredGate_NoAnnotations(t *testing.T) {
	_, ok := FilteredGate(&cobra.Command{Use: "dr"}, "enclave")

	assert.False(t, ok)
}

func TestGatedCommandError_Message(t *testing.T) {
	err := &GatedCommandError{Token: "enclave", Path: "enclave", Gate: GateEnclave}

	assert.Equal(t,
		"unknown command: enclave\n\n\"enclave\" is behind a feature gate. To enable it:\n  export DATAROBOT_CLI_FEATURE_ENCLAVE=true",
		err.Error())
}

// TestGatedFeatureError_Message pins the wording: it names what was asked for
// and the env var that enables it.
func TestGatedFeatureError_Message(t *testing.T) {
	err := &GatedFeatureError{Feature: "dr auth login --oauth", Gate: GateOAuthLogin}

	assert.Equal(t,
		"dr auth login --oauth is behind a feature gate. To enable it:\n  export DATAROBOT_CLI_FEATURE_OAUTH_LOGIN=true",
		err.Error())
}
