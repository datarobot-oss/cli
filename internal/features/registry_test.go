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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRegistry_SeededGates pins the registered gates: their names must stay
// stable because users enable them via DATAROBOT_CLI_FEATURE_<NAME>.
func TestRegistry_SeededGates(t *testing.T) {
	gates := AllGates()
	require.Len(t, gates, 4)

	names := make([]string, 0, len(gates))
	for _, gate := range gates {
		names = append(names, gate.Name)
	}

	assert.Equal(t, []string{"enclave", "pipeline", "platform-doctor", "workload-alpha"}, names,
		"AllGates must be sorted by name")

	for _, gate := range gates {
		assert.Equal(t, StageAlpha, gate.Stage)
		assert.NotEmpty(t, gate.Description)
		assert.NotEmpty(t, gate.Since)
	}
}

// TestRegistry_SeededTombstones pins the graduated gates: their names and
// versions are user-facing (stale-env-var warnings name the graduation
// release), so a change here is a user-visible change.
func TestRegistry_SeededTombstones(t *testing.T) {
	tombstones := AllTombstones()
	require.Len(t, tombstones, 4)

	byName := make(map[string]Tombstone, len(tombstones))
	for _, tombstone := range tombstones {
		byName[tombstone.Name] = tombstone
	}

	assert.Equal(t, "v0.19.0", byName["build-studio"].GraduatedIn)
	assert.Equal(t, "v0.2.76", byName["private-ca"].GraduatedIn)
	assert.Equal(t, "v0.9.0", byName["workload"].GraduatedIn)
	assert.Equal(t, "v0.28.0", byName["platform-info"].GraduatedIn)

	// workload-alpha graduated in v0.13.1 and was reintroduced for workload
	// subcommands still in alpha, so it is a registry entry again.
	_, ok := byName["workload-alpha"]
	assert.False(t, ok)
}

// TestRegistry_Lookups covers the happy and miss paths of the three lookup
// helpers, which gate-introspection and stale-gate warning callers build on.
func TestRegistry_Lookups(t *testing.T) {
	gate, ok := LookupGate(GatePlatformDoctor)
	assert.True(t, ok)
	assert.Equal(t, GatePlatformDoctor, gate.Name)

	_, ok = LookupGate("platform-info")
	assert.False(t, ok, "graduated gates are tombstones, not registry entries")

	_, ok = LookupGate("nonexistent")
	assert.False(t, ok)

	tombstone, ok := LookupTombstone("workload")
	assert.True(t, ok)
	assert.Equal(t, "v0.9.0", tombstone.GraduatedIn)

	_, ok = LookupTombstone(GateEnclave)
	assert.False(t, ok, "active gates must not carry tombstones")

	_, ok = LookupTombstone("nonexistent")
	assert.False(t, ok)

	assert.True(t, Registered(GateEnclave))
	assert.False(t, Registered("workload"))
	assert.False(t, Registered("nonexistent"))
}

// TestRegistry_TombstoneNamesAreDistinctFromGates guards the lifecycle
// invariant: a gate name lives either in the registry or in the tombstones,
// never both and never split.
func TestRegistry_TombstoneNamesAreDistinctFromGates(t *testing.T) {
	for _, tombstone := range AllTombstones() {
		assert.False(t, Registered(tombstone.Name),
			"tombstone %q must not also be a registered gate", tombstone.Name)
	}
}

// TestRegistry_EnvVarNamesAreUnique pins that no two gate or tombstone names
// share an environment variable. EnvVarName maps hyphens to underscores, so
// "a-b" and "a_b" would collide, and both the provider and the stale-variable
// scan key on the variable name.
func TestRegistry_EnvVarNamesAreUnique(t *testing.T) {
	gates := AllGates()
	tombstones := AllTombstones()
	names := make([]string, 0, len(gates)+len(tombstones))

	for _, gate := range gates {
		names = append(names, gate.Name)
	}

	for _, tombstone := range tombstones {
		names = append(names, tombstone.Name)
	}

	seen := make(map[string]string, len(names))

	for _, name := range names {
		envVar := EnvVarName(name)

		if other, dup := seen[envVar]; dup {
			t.Errorf("%q and %q both map to %s", other, name, envVar)
		}

		seen[envVar] = name
	}
}
