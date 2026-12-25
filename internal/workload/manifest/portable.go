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

package manifest

const endpointVarName = "DATAROBOT_ENDPOINT"

// Portable returns the live view for another install: no workload binding, and
// every credential reference reset to CredentialPlaceholder, since both are
// issued per install. The platform gives each pod its own DATAROBOT_ENDPOINT,
// so a copy naming the source install's would send the migrated workload to the
// wrong API; it is dropped. The second value is how many references were reset,
// the third whether an endpoint variable was dropped.
func (l Live) Portable() (Live, int, bool) {
	portable := l
	portable.WorkloadID = ""
	portable.Spec = deepCopyMap(l.Spec)
	portable.Runtime = deepCopyMap(l.Runtime)

	reset := resetCredentialIDs(portable.Spec) + resetCredentialIDs(portable.Runtime)
	dropped := dropEndpointVar(portable.Spec) + dropEndpointVar(portable.Runtime)

	return portable, reset, dropped > 0
}

// Comparable is the payload as two environments compare it: without the workload
// binding, which Compile already lifted out, and with every credential id put
// back to the placeholder.
func (c *Compiled) Comparable() (map[string]any, error) {
	doc, err := c.decode()
	if err != nil {
		return nil, err
	}

	resetCredentialIDs(doc)

	return doc, nil
}

// dropEndpointVar removes DATAROBOT_ENDPOINT from every environment variable list under node.
func dropEndpointVar(node any) int {
	dropped := 0

	walkEnvVarLists(node, func(list []any) []any {
		kept := make([]any, 0, len(list))

		for _, item := range list {
			if entry, ok := item.(map[string]any); ok && stringAt(entry, keyName) == endpointVarName {
				dropped++

				continue
			}

			kept = append(kept, item)
		}

		return kept
	})

	return dropped
}

// resetCredentialIDs resets every credential-backed environment variable under node.
func resetCredentialIDs(node any) int {
	reset := 0

	walkEnvVarEntries(node, func(entry map[string]any) {
		if stringAt(entry, keySource) != credentialSource {
			return
		}

		entry[keyDRCredentialID] = CredentialPlaceholder
		reset++
	})

	return reset
}
