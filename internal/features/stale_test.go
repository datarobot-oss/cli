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
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStaleEnvWarnings(t *testing.T) {
	tests := []struct {
		name    string
		environ []string
		want    []string
	}{
		{
			name:    "no feature variables",
			environ: []string{"PATH=/usr/bin", "DATAROBOT_ENDPOINT=https://example.com"},
			want:    []string{},
		},
		{
			name:    "active gate is not stale",
			environ: []string{EnvVarName(GateEnclave) + "=true", EnvVarName(GatePipeline) + "=false"},
			want:    []string{},
		},
		{
			name:    "empty value is treated as unset",
			environ: []string{"DATAROBOT_CLI_FEATURE_WORKLOAD_ALPHA=", "DATAROBOT_CLI_FEATURE_TYPO="},
			want:    []string{},
		},
		{
			name:    "bare prefix is ignored",
			environ: []string{"DATAROBOT_CLI_FEATURE_=true"},
			want:    []string{},
		},
		{
			name:    "tombstoned gate",
			environ: []string{"DATAROBOT_CLI_FEATURE_WORKLOAD_ALPHA=true"},
			want: []string{
				"DATAROBOT_CLI_FEATURE_WORKLOAD_ALPHA is no longer needed: the workload-alpha feature graduated in v0.13.1. Remove it from your environment.",
			},
		},
		{
			name:    "unknown gate",
			environ: []string{"DATAROBOT_CLI_FEATURE_ENCLAV=1"},
			want: []string{
				"DATAROBOT_CLI_FEATURE_ENCLAV does not match any feature gate in this version of dr. " +
					"Check the spelling against `dr self features`, or upgrade dr if the gate belongs to a newer release.",
			},
		},
		{
			name: "multiple variables are sorted by name",
			environ: []string{
				"DATAROBOT_CLI_FEATURE_ZZZ=true",
				"DATAROBOT_CLI_FEATURE_BUILD_STUDIO=true",
				EnvVarName(GateEnclave) + "=true",
			},
			want: []string{
				"DATAROBOT_CLI_FEATURE_BUILD_STUDIO is no longer needed: the build-studio feature graduated in v0.19.0. Remove it from your environment.",
				"DATAROBOT_CLI_FEATURE_ZZZ does not match any feature gate in this version of dr. " +
					"Check the spelling against `dr self features`, or upgrade dr if the gate belongs to a newer release.",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, StaleEnvWarnings(tt.environ))
		})
	}
}

// TestStaleEnvWarningsCoversEveryTombstone keeps the message wiring honest as
// tombstones are added: each one must produce a "graduated in" line carrying
// its own version.
func TestStaleEnvWarningsCoversEveryTombstone(t *testing.T) {
	for _, tombstone := range AllTombstones() {
		got := StaleEnvWarnings([]string{EnvVarName(tombstone.Name) + "=true"})

		if assert.Len(t, got, 1, tombstone.Name) {
			assert.Contains(t, got[0], "graduated in "+tombstone.GraduatedIn, tombstone.Name)
		}
	}
}

// TestStaleEnvWarningsFoldsCaseWhereTheOSDoes covers Windows, where os.Getenv
// matches names case-insensitively: a mixed-case variable for an active gate
// really enables it and must not be reported, while the warning for a retired
// gate still names the variable exactly as the user spelled it.
func TestStaleEnvWarningsFoldsCaseWhereTheOSDoes(t *testing.T) {
	original := envKeysCaseInsensitive

	t.Cleanup(func() { envKeysCaseInsensitive = original })

	environ := []string{
		"DATAROBOT_CLI_FEATURE_Enclave=true",
		"datarobot_cli_feature_workload_alpha=true",
	}

	envKeysCaseInsensitive = false

	got := StaleEnvWarnings(environ)

	if assert.Len(t, got, 1, "names are case-sensitive here, so only the upper-case prefix is scanned") {
		assert.Contains(t, got[0], "DATAROBOT_CLI_FEATURE_Enclave does not match any feature gate")
	}

	envKeysCaseInsensitive = true

	got = StaleEnvWarnings(environ)

	if assert.Len(t, got, 1, "the mixed-case active gate is skipped; the retired one is reported") {
		assert.True(t, strings.HasPrefix(got[0], "datarobot_cli_feature_workload_alpha is no longer needed"), got[0])
	}
}
