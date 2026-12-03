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

import "sort"

// Canonical gate names. These constants are the single source of truth for
// gate names: call sites pass them to SetGate, and the registry-walk test in
// cmd fails on any feature-gate annotation that does not name a gate
// registered below — a typo can no longer silently hide a command.
const (
	GateEnclave        = "enclave"
	GatePipeline       = "pipeline"
	GatePlatformInfo   = "platform-info"
	GatePlatformDoctor = "platform-doctor"
)

// Stage describes where a feature is in its release lifecycle.
type Stage string

const (
	// StageAlpha marks a feature hidden from help and completion, available
	// only when its gate is enabled. This is the only stage carried by
	// registry entries today: at GA the annotation is removed from the
	// command and the gate moves to the tombstones.
	StageAlpha Stage = "alpha"

	// StageGA marks a generally available feature. No registry entry carries
	// it yet (GA removes the annotation), but the stage exists so a future
	// visible-but-settling state can be added without reshaping the registry.
	StageGA Stage = "ga"
)

// Gate describes a registered feature gate.
type Gate struct {
	// Name is the gate's canonical name, as used in its
	// DATAROBOT_CLI_FEATURE_<NAME> environment variable.
	Name string

	// Stage is the feature's current release stage.
	Stage Stage

	// Since is the first CLI release the gate shipped in, or "unreleased"
	// while it sits on main without a tag.
	Since string

	// Description is a one-line summary of what the gate covers, shown by
	// `dr self features`.
	Description string

	// DocsURL links to user-facing documentation, when the feature has a
	// docs page.
	DocsURL string
}

// Tombstone records a gate that has graduated: its annotation was removed and
// the feature is generally available. Tombstones let the CLI diagnose stale
// DATAROBOT_CLI_FEATURE_* variables ("no longer needed") instead of silently
// ignoring them. A tombstone is a lifecycle record, not a permanent name
// reservation: if a gate is reintroduced (as pipeline's was), the tombstone is
// replaced by a registry entry.
type Tombstone struct {
	// Name is the retired gate's canonical name.
	Name string

	// GraduatedIn is the first CLI release that shipped without the gate.
	GraduatedIn string

	// Note is optional context, e.g. what the gate used to cover.
	Note string
}

// gates is the registry of active feature gates. Every command carrying a
// feature-gate annotation must reference a name registered here.
var gates = map[string]Gate{
	GateEnclave: {
		Name:        GateEnclave,
		Stage:       StageAlpha,
		Since:       "v0.2.60",
		Description: "Enclave (outpost) management commands",
	},

	GatePipeline: {
		Name:        GatePipeline,
		Stage:       StageAlpha,
		Since:       "v0.2.69",
		Description: "AI/ML pipeline management (Private Preview on DataRobot 11.15+; graduated once and re-gated)",
	},

	GatePlatformInfo: {
		Name:        GatePlatformInfo,
		Stage:       StageAlpha,
		Since:       "v0.23.0",
		Description: "dr info, while its name and output settle",
	},

	GatePlatformDoctor: {
		Name:        GatePlatformDoctor,
		Stage:       StageAlpha,
		Since:       "unreleased",
		Description: "dr doctor, the install and Workload deploy checks",
	},
}

// tombstones records graduated gates so stale env vars can be diagnosed.
// Versions were verified against the tags containing each removal commit.
var tombstones = map[string]Tombstone{
	"workload": {
		Name:        "workload",
		GraduatedIn: "v0.9.0",
		Note:        "covered dr workload and dr artifact (RAPTOR-20300); config/up/promote stayed behind workload-alpha",
	},

	"workload-alpha": {
		Name:        "workload-alpha",
		GraduatedIn: "v0.13.1",
		Note:        "covered workload config, up and promote (RAPTOR-21044)",
	},

	"build-studio": {
		Name:        "build-studio",
		GraduatedIn: "v0.19.0",
		Note:        "covered dr build-studio (AECO-1278)",
	},

	"private-ca": {
		Name:        "private-ca",
		GraduatedIn: "v0.2.76",
		Note:        "a runtime check gating private-CA TLS flags, replaced by universal flags (CFX-6852)",
	},
}

// Registered reports whether name is an active gate in the registry.
func Registered(name string) bool {
	_, ok := gates[name]

	return ok
}

// LookupGate returns the registered gate with the given name.
func LookupGate(name string) (Gate, bool) {
	gate, ok := gates[name]

	return gate, ok
}

// LookupTombstone returns the tombstone recorded for a graduated gate.
func LookupTombstone(name string) (Tombstone, bool) {
	tombstone, ok := tombstones[name]

	return tombstone, ok
}

// AllGates returns every registered gate sorted by name, so callers (tests,
// `dr self features`) render deterministic output.
func AllGates() []Gate {
	names := make([]string, 0, len(gates))

	for name := range gates {
		names = append(names, name)
	}

	sort.Strings(names)

	out := make([]Gate, 0, len(names))

	for _, name := range names {
		out = append(out, gates[name])
	}

	return out
}

// AllTombstones returns every tombstone sorted by name.
func AllTombstones() []Tombstone {
	names := make([]string, 0, len(tombstones))

	for name := range tombstones {
		names = append(names, name)
	}

	sort.Strings(names)

	out := make([]Tombstone, 0, len(names))

	for _, name := range names {
		out = append(out, tombstones[name])
	}

	return out
}
