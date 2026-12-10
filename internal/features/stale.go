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
	"fmt"
	"slices"
	"strings"

	"github.com/datarobot/cli/internal/config"
)

// envPrefix is the common prefix of every gate-enabling environment variable.
var envPrefix = config.EnvPrefix + "FEATURE_"

// StaleEnvWarnings scans environ (in os.Environ form, "KEY=value") for
// DATAROBOT_CLI_FEATURE_* variables that no longer enable anything and returns
// one human-readable line per variable, sorted by variable name.
//
// A gate that graduated (tombstone) or was never registered leaves its
// variable silently ignored, so a user who set it to unlock a command gets a
// bare "unknown command". Variables that are empty are skipped, because the
// provider treats an empty value as unset. Variables for active gates are
// never reported, whatever their value.
func StaleEnvWarnings(environ []string) []string {
	active := make(map[string]struct{}, len(gates))

	for _, gate := range gates {
		active[EnvVarName(gate.Name)] = struct{}{}
	}

	retired := make(map[string]Tombstone, len(tombstones))

	for _, tombstone := range tombstones {
		retired[EnvVarName(tombstone.Name)] = tombstone
	}

	var keys []string

	for _, kv := range environ {
		key, value, _ := strings.Cut(kv, "=")

		if value == "" || len(key) <= len(envPrefix) || !strings.HasPrefix(key, envPrefix) {
			continue
		}

		if _, ok := active[key]; ok {
			continue
		}

		keys = append(keys, key)
	}

	slices.Sort(keys)

	warnings := make([]string, 0, len(keys))

	for _, key := range keys {
		if tombstone, ok := retired[key]; ok {
			warnings = append(warnings, fmt.Sprintf(
				"%s is no longer needed: the %s feature graduated in %s. Remove it from your environment.",
				key, tombstone.Name, tombstone.GraduatedIn))

			continue
		}

		warnings = append(warnings, fmt.Sprintf(
			"%s does not match any feature gate in this version of dr. "+
				"Check the spelling against `dr self features`, or upgrade dr if the gate belongs to a newer release.", key))
	}

	return warnings
}
