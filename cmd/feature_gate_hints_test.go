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

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/datarobot/cli/internal/cli"
	"github.com/datarobot/cli/internal/features"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runIsolatedRoot builds a fresh tree and runs args through executeRoot, the
// same error-reporting path the binary uses, returning stdout and stderr.
func runIsolatedRoot(t *testing.T, args ...string) (string, string, error) {
	t.Helper()

	root := newIsolatedRootCmd()

	var stdout, stderr bytes.Buffer

	root.SetOut(&stdout)
	root.SetErr(&stderr)

	err := executeRoot(context.Background(), root.Command, args)

	return stdout.String(), stderr.String(), err
}

func TestGatedCommandHint_TopLevel(t *testing.T) {
	t.Setenv(features.EnvVarName(features.GateEnclave), "")

	for _, token := range []string{"enclave", "outposts", "ENCLAVE"} {
		t.Run(token, func(t *testing.T) {
			stdout, stderr, err := runIsolatedRoot(t, token, "list")

			var gated *features.GatedCommandError

			require.ErrorAs(t, err, &gated)
			assert.Equal(t, features.GateEnclave, gated.Gate)

			assert.Empty(t, stdout, "the hint belongs on stderr only")
			assert.Contains(t, stderr, "Error: unknown command: "+token)
			assert.Contains(t, stderr, `"`+token+`" is behind a feature gate. To enable it:`)
			assert.Contains(t, stderr, "export DATAROBOT_CLI_FEATURE_ENCLAVE=true")
			assert.NotContains(t, stderr, "Usage:", "the hint replaces the root usage block")
		})
	}
}

func TestGatedCommandHint_JSONOutputStaysOnStderr(t *testing.T) {
	t.Setenv(features.EnvVarName(features.GateEnclave), "")

	stdout, stderr, err := runIsolatedRoot(t, "enclave", "list", "--output-format", "json")

	require.Error(t, err)
	assert.Empty(t, stdout)

	var payload map[string]any

	require.NoError(t, json.Unmarshal([]byte(stderr), &payload), "stderr must be a single JSON value: %q", stderr)
	assert.Contains(t, stderr, "DATAROBOT_CLI_FEATURE_ENCLAVE")
}

func TestUnknownCommand_UnchangedByGateHints(t *testing.T) {
	stdout, stderr, err := runIsolatedRoot(t, "notacommand")

	require.Error(t, err)

	var gated *features.GatedCommandError

	assert.NotErrorAs(t, err, &gated)
	assert.Equal(t, "unknown command: notacommand", err.Error())
	assert.NotContains(t, stdout+stderr, "feature gate")
	assert.Contains(t, stdout+stderr, "Usage:", "a genuinely unknown command still prints usage")
}

func TestGatedCommand_StillHiddenFromHelpAndCompletion(t *testing.T) {
	t.Setenv(features.EnvVarName(features.GateEnclave), "")

	help, _, err := runIsolatedRoot(t, "--help")

	require.NoError(t, err)
	assert.NotContains(t, help, "enclave")

	completion, _, err := runIsolatedRoot(t, "__complete", "")

	require.NoError(t, err)
	assert.NotContains(t, completion, "enclave")
	assert.NotContains(t, completion, "outpost")
}

func TestGatedCommand_EnabledRunsNormally(t *testing.T) {
	t.Setenv(features.EnvVarName(features.GateEnclave), "true")

	stdout, _, err := runIsolatedRoot(t, "enclave", "--help")

	require.NoError(t, err)
	assert.Contains(t, stdout, "dr enclave")

	// An unknown token below an enabled gate gets the plain error.
	_, _, err = runIsolatedRoot(t, "enclave", "bogus")

	require.Error(t, err)
	assert.Equal(t, "unknown command: bogus", err.Error())
}

// TestGatedCommandHint_NestedSubcommand covers a gate on a subcommand
// registered through a nested cli.CommandAdder. No built-in subcommand is
// gated today, so the tree is synthetic.
func TestGatedCommandHint_NestedSubcommand(t *testing.T) {
	t.Setenv(features.EnvVarName(features.GateEnclave), "")

	root := &cobra.Command{Use: "dr", SilenceErrors: true}
	parent := &cobra.Command{Use: "group"}
	visible := &cobra.Command{Use: "visible", RunE: func(_ *cobra.Command, _ []string) error { return nil }}
	hidden := &cobra.Command{Use: "hidden", RunE: func(_ *cobra.Command, _ []string) error { return nil }}

	features.SetGate(hidden, features.GateEnclave)

	adder := &cli.CommandAdder{Command: parent}
	adder.AddCommand(visible, hidden)

	root.AddCommand(parent)
	setUnknownArgGuards(root)

	var out bytes.Buffer

	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"group", "hidden"})

	err := root.Execute()

	var gated *features.GatedCommandError

	require.ErrorAs(t, err, &gated)
	assert.Equal(t, "group hidden", gated.Path)
	assert.Contains(t, err.Error(), `"group hidden" is behind a feature gate`)
	assert.NotContains(t, out.String(), "Usage:")
}

// TestGatedCommandHint_WithUnknownFlag covers flags the root does not know.
// Cobra parses flags before Args runs, so without the root FlagErrorFunc these
// would report "unknown flag" plus the root usage block instead of the hint.
func TestGatedCommandHint_WithUnknownFlag(t *testing.T) {
	t.Setenv(features.EnvVarName(features.GateEnclave), "")
	t.Setenv(features.EnvVarName(features.GatePipeline), "")
	t.Setenv(features.EnvVarName(features.GatePlatformDoctor), "")

	tests := []struct {
		args []string
		gate string
	}{
		{args: []string{"enclave", "list", "--foo"}, gate: features.GateEnclave},
		{args: []string{"enclave", "--foo"}, gate: features.GateEnclave},
		{args: []string{"enclave", "-x", "list"}, gate: features.GateEnclave},
		{args: []string{"pipeline", "run", "--file", "x"}, gate: features.GatePipeline},
		{args: []string{"doctor", "--fix"}, gate: features.GatePlatformDoctor},
	}

	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			stdout, stderr, err := runIsolatedRoot(t, tt.args...)

			var gated *features.GatedCommandError

			require.ErrorAs(t, err, &gated)
			assert.Equal(t, tt.gate, gated.Gate)
			assert.Empty(t, stdout)
			assert.Contains(t, stderr, "export "+features.EnvVarName(tt.gate)+"=true")
			assert.NotContains(t, stderr, "Usage:")
		})
	}
}

func TestGatedCommandHint_WithUnknownFlagJSON(t *testing.T) {
	t.Setenv(features.EnvVarName(features.GateEnclave), "")

	stdout, stderr, err := runIsolatedRoot(t, "enclave", "list", "--foo", "--output-format", "json")

	require.Error(t, err)
	assert.Empty(t, stdout)

	var payload map[string]any

	require.NoError(t, json.Unmarshal([]byte(stderr), &payload), "stderr must be a single JSON value: %q", stderr)
	assert.Contains(t, stderr, "DATAROBOT_CLI_FEATURE_ENCLAVE")
}

// TestUnknownFlag_UnchangedOutsideGates checks real flag errors keep their
// message and usage output when no filtered command is involved.
func TestUnknownFlag_UnchangedOutsideGates(t *testing.T) {
	t.Setenv(features.EnvVarName(features.GateEnclave), "")

	for _, args := range [][]string{{"foo", "--bar"}, {"self", "version", "--bogus"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			stdout, stderr, err := runIsolatedRoot(t, args...)

			require.Error(t, err)

			var gated *features.GatedCommandError

			assert.NotErrorAs(t, err, &gated)
			assert.Contains(t, err.Error(), "unknown flag: --")
			assert.Contains(t, stdout+stderr, "Usage:")
		})
	}

	// With the gate on, a bad flag on the real command is a plain flag error.
	t.Setenv(features.EnvVarName(features.GateEnclave), "true")

	_, _, err := runIsolatedRoot(t, "enclave", "list", "--foo")

	require.Error(t, err)

	var gated *features.GatedCommandError

	assert.NotErrorAs(t, err, &gated)
	assert.Contains(t, err.Error(), "unknown flag: --foo")
}
