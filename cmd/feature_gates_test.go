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
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/datarobot/cli/internal/cli"
	"github.com/datarobot/cli/internal/features"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// allowAllGates enables every gate by name, registered or not.
type allowAllGates struct{}

func (allowAllGates) IsEnabled(string) bool { return true }

// useAllowAllGates swaps in allowAllGates for the test. cli.CommandAdder drops
// a gated command whose gate is off at registration, so a command with an
// unregistered gate would never reach the annotation walk under the default
// env-var provider. Enabling everything keeps every gated command in the tree.
// The swap is process-global; the default provider is restored on cleanup.
//
// This is a stopgap. Once cli.CommandAdder records the gate of each command it
// filters out, the walk can read those recorded names from the tree and this
// helper, with features.NewEnvProvider, can be removed.
func useAllowAllGates(t *testing.T) {
	t.Helper()

	features.SetProvider(allowAllGates{})
	t.Cleanup(func() { features.SetProvider(features.NewEnvProvider()) })
}

// TestFeatureGateAnnotationsAreRegistered walks the fully-built command tree
// and fails on any feature-gate annotation that does not name a gate in the
// features registry. This keeps the annotation honest: SetGate is fed a string
// constant, and without this walk a typo or an unregistered name would
// silently hide a command forever (the gate can never be enabled).
//
// The tree is built with every gate enabled, registered or not, so gated
// commands stay in it and get walked too.
func TestFeatureGateAnnotationsAreRegistered(t *testing.T) {
	require.NotEmpty(t, features.AllGates(), "the registry must not be emptied")

	useAllowAllGates(t)

	root := newIsolatedRootCmd()

	assert.Empty(t, unregisteredGateAnnotations(root.Command))

	// Prove the walk actually visited gated commands rather than a tree they
	// were filtered out of.
	for _, path := range []string{"dr enclave", "dr pipeline", "dr info", "dr doctor"} {
		assert.NotNil(t, findCommandByPath(root.Command, path),
			"%s should be in the tree with its gate enabled", path)
	}
}

// TestUnregisteredGateAnnotationsAreReported guards the walk itself: a nested
// command with an unregistered gate must be reported, and a registered one on
// the same parent must not be.
func TestUnregisteredGateAnnotationsAreReported(t *testing.T) {
	useAllowAllGates(t)

	root := &cobra.Command{Use: "dr"}
	parent := &cobra.Command{Use: "parent"}

	(&cli.CommandAdder{Command: root}).AddCommand(parent)

	typo := &cobra.Command{Use: "typo"}
	features.SetGate(typo, "not-a-registered-gate")

	registered := &cobra.Command{Use: "registered"}
	features.SetGate(registered, features.GateEnclave)

	(&cli.CommandAdder{Command: parent}).AddCommand(typo, registered)

	require.NotNil(t, findCommandByPath(root, "dr parent typo"),
		"the command with the unregistered gate must stay in the tree for the walk to see it")

	violations := unregisteredGateAnnotations(root)

	require.Len(t, violations, 1)
	assert.Contains(t, violations[0], "dr parent typo")
	assert.Contains(t, violations[0], "not-a-registered-gate")
}

// unregisteredGateAnnotations returns one message per feature-gate annotation
// on cmd or its subtree that names a gate missing from the registry.
func unregisteredGateAnnotations(cmd *cobra.Command) []string {
	var violations []string

	if gate, ok := cmd.Annotations[features.AnnotationKey]; ok && !features.Registered(gate) {
		violations = append(violations, fmt.Sprintf(
			"%s carries feature-gate annotation %q, which is not in the features registry", cmd.CommandPath(), gate))
	}

	for _, sub := range cmd.Commands() {
		violations = append(violations, unregisteredGateAnnotations(sub)...)
	}

	return violations
}

// TestWarnStaleFeatureGates covers the startup wiring: stale variables yield
// one prefixed line each on the writer, and a clean environment stays silent.
func TestWarnStaleFeatureGates(t *testing.T) {
	var out bytes.Buffer

	warnStaleFeatureGates(&out, []string{
		"PATH=/usr/bin",
		features.EnvVarName(features.GateEnclave) + "=true",
		"DATAROBOT_CLI_FEATURE_WORKLOAD_ALPHA=true",
		"DATAROBOT_CLI_FEATURE_NOPE=true",
	})

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")

	require.Len(t, lines, 2)
	assert.Contains(t, lines[0], "Warning: DATAROBOT_CLI_FEATURE_NOPE does not match any feature gate")
	assert.Contains(t, lines[1], "Warning: DATAROBOT_CLI_FEATURE_WORKLOAD_ALPHA is no longer needed")
	assert.Contains(t, lines[1], "graduated in v0.13.1")

	out.Reset()
	warnStaleFeatureGates(&out, []string{"PATH=/usr/bin", features.EnvVarName(features.GatePipeline) + "=true"})
	assert.Empty(t, out.String())
}

// TestStaleWarningsShareStderrWithTheJSONError pins the JSON-mode contract:
// stdout stays empty, each stale-gate warning is one "Warning:" line on stderr,
// and the error envelope is still the single JSON line a caller can pick out
// of that shared stderr (see docs/development/flags.md, "JSON errors").
func TestStaleWarningsShareStderrWithTheJSONError(t *testing.T) {
	t.Setenv(outputFormatEnvVar, "")

	root := NewIsolatedRootFactory().Build()

	root.AddCommand(&cobra.Command{
		Use:           "stub",
		Args:          cobra.NoArgs,
		SilenceErrors: true,
		RunE:          func(_ *cobra.Command, _ []string) error { return errors.New("boom") },
	})

	var stdout, stderr bytes.Buffer

	root.SetOut(&stdout)
	root.SetErr(&stderr)

	// Same order as ExecuteContext: warn first, then run the command.
	warnStaleFeatureGates(root.ErrOrStderr(), []string{
		"DATAROBOT_CLI_FEATURE_WORKLOAD_ALPHA=true",
		"DATAROBOT_CLI_FEATURE_NOPE=true",
	})

	err := executeRoot(context.Background(), root.Command, []string{"stub", "--output-format", "json"})
	require.Error(t, err)

	assert.Empty(t, stdout.String())

	lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")

	require.Len(t, lines, 3, "two warnings, then the error envelope: %q", stderr.String())

	for _, line := range lines[:2] {
		assert.True(t, strings.HasPrefix(line, "Warning: "), line)
		assert.False(t, json.Valid([]byte(line)), "a warning must not parse as JSON: %q", line)
	}

	assert.JSONEq(t, `{"error":{"message":"boom"}}`, lines[2])
}

func TestIsCompletionRequest(t *testing.T) {
	assert.True(t, isCompletionRequest([]string{cobra.ShellCompRequestCmd, "tem"}))
	assert.True(t, isCompletionRequest([]string{cobra.ShellCompNoDescRequestCmd, ""}))
	assert.False(t, isCompletionRequest([]string{"template", "list"}))
	assert.False(t, isCompletionRequest(nil))
}
