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
	"os"
	"strings"
	"testing"

	"github.com/datarobot/cli/internal/features"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFeatureGateAnnotationsAreRegistered walks the fully-built command tree
// and fails on any feature-gate annotation that does not name a gate in the
// features registry. This keeps the annotation honest: SetGate is fed a string
// constant, and without this walk a typo or an unregistered name would
// silently hide a command forever (the gate can never be enabled).
//
// The tree is built with every registered gate enabled so gated commands stay
// in it and get walked too.
func TestFeatureGateAnnotationsAreRegistered(t *testing.T) {
	// Neutralize every ambient DATAROBOT_CLI_FEATURE_* variable first (the
	// repo's gitignored .env sets some), then enable exactly the registered
	// gates, so the tree contains precisely the gated commands this repo has.
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")

		if strings.HasPrefix(key, "DATAROBOT_CLI_FEATURE_") {
			t.Setenv(key, "")
		}
	}

	registered := features.AllGates()
	require.NotEmpty(t, registered, "the registry must not be emptied")

	for _, gate := range registered {
		t.Setenv(features.EnvVarName(gate.Name), "true")
	}

	root := newIsolatedRootCmd()

	walkFeatureGateAnnotations(t, root.Command)

	// Prove the walk actually visited gated commands rather than a tree they
	// were filtered out of.
	for _, path := range []string{"dr enclave", "dr pipeline", "dr info", "dr doctor"} {
		assert.NotNil(t, findCommandByPath(root.Command, path),
			"%s should be in the tree with its gate enabled", path)
	}
}

// walkFeatureGateAnnotations recursively asserts every feature-gate
// annotation on cmd and its subtree names a registered gate.
func walkFeatureGateAnnotations(t *testing.T, cmd *cobra.Command) {
	t.Helper()

	if gate, ok := cmd.Annotations[features.AnnotationKey]; ok {
		assert.True(t, features.Registered(gate),
			"%s carries feature-gate annotation %q, which is not in the features registry", cmd.CommandPath(), gate)
	}

	for _, sub := range cmd.Commands() {
		walkFeatureGateAnnotations(t, sub)
	}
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
	assert.Equal(t, "Warning: DATAROBOT_CLI_FEATURE_NOPE does not match any feature gate in this version of dr. "+
		"Check the spelling, or upgrade dr if the gate belongs to a newer release.", lines[0])
	assert.Contains(t, lines[1], "Warning: DATAROBOT_CLI_FEATURE_WORKLOAD_ALPHA is no longer needed")
	assert.Contains(t, lines[1], "graduated in v0.13.1")

	out.Reset()
	warnStaleFeatureGates(&out, []string{"PATH=/usr/bin", features.EnvVarName(features.GatePipeline) + "=true"})
	assert.Empty(t, out.String())
}
