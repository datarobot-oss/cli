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

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func lookupFrom(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := env[name]

		return value, ok
	}
}

func TestExpandString(t *testing.T) {
	lookup := lookupFrom(map[string]string{"ID": "abc", "EMPTY": "", "N": "42"})

	cases := map[string]string{
		"$ID":                    "abc",
		"${ID}":                  "abc",
		"pre-${ID}-post":         "pre-abc-post",
		"$ID/x":                  "abc/x",
		"dr-credential:${ID}/k":  "dr-credential:abc/k",
		"${EMPTY}":               "",
		"${EMPTY:-fallback}":     "fallback",
		"${UNSET:-fallback}":     "fallback",
		"${UNSET:-}":             "",
		"${ID:-fallback}":        "abc",
		"$$ID":                   "$ID",
		"cost 5$":                "cost 5$",
		"^a$ and $1 and $ x":     "^a$ and $1 and $ x",
		"no reference":           "no reference",
		"$N$ID":                  "42abc",
		"${UNSET:-a:-b}":         "a:-b",
		"${UNSET:-has spaces}  ": "has spaces  ",
	}

	for in, want := range cases {
		got, problems := expandString(in, lookup)
		assert.Empty(t, problems, in)
		assert.Equal(t, want, got, in)
	}
}

func TestExpandString_Problems(t *testing.T) {
	lookup := lookupFrom(map[string]string{})

	cases := map[string]string{
		"$UNSET":       "environment variable UNSET is not set",
		"${UNSET}":     "environment variable UNSET is not set",
		"${1BAD}":      "${1BAD} is not a variable reference",
		"${}":          "${} is not a variable reference",
		"${A-b}":       "${A-b} is not a variable reference",
		"${unclosed":   "has a '${' with no closing '}'",
		"x-${A:-b":     "has a '${' with no closing '}'",
		"$A and ${B}":  "environment variable A is not set",
		"${UNSET:+no}": "${UNSET:+no} is not a variable reference",
	}

	for in, want := range cases {
		_, problems := expandString(in, lookup)
		require.NotEmpty(t, problems, in)
		assert.Contains(t, problems[0], want, in)
	}

	_, problems := expandString("$A and ${B}", lookup)
	assert.Len(t, problems, 2, "every unset variable is reported, not just the first")
}

const expandManifest = `workloadId: $NOT_EXPANDED
name: my-app
useCaseId: $USE_CASE_ID
artifact:
  name: my-app-artifact
  spec:
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            port: 8080
            imageUri: nginx:latest
            environmentVars:
              - name: MEMORY_SPACE_ID
                value: $MEMORY_SPACE_ID
              - name: ENABLED
                value: ${ENABLED}
              - name: OPTIONAL
                value: ${OPTIONAL:-}
              - name: SECRET
                value: dr-credential:${CRED_ID}/apiToken
              - name: LITERAL
                value: literal$
`

func TestExpandEnv_ExpandsValuesOnly(t *testing.T) {
	m, err := Parse([]byte(expandManifest), "")
	require.NoError(t, err)

	err = m.ExpandEnv(lookupFrom(map[string]string{
		"USE_CASE_ID":     "uc1",
		"MEMORY_SPACE_ID": "ms1",
		"ENABLED":         "true",
		"CRED_ID":         "68f0cccc0000000000000003",
	}))
	require.NoError(t, err)

	assert.Equal(t, "$NOT_EXPANDED", m.WorkloadID(), "workloadId is the CLI's and is never expanded")

	compiled, err := m.Compile()
	require.NoError(t, err)

	var payload map[string]any

	require.NoError(t, json.Unmarshal(compiled.Payload, &payload))
	assert.Equal(t, "uc1", payload["useCaseId"])

	vars := payload["artifact"].(map[string]any)["spec"].(map[string]any)["containerGroups"].([]any)[0].(map[string]any)["containers"].([]any)[0].(map[string]any)["environmentVars"].([]any)

	assert.Equal(t, "ms1", vars[0].(map[string]any)["value"])
	assert.Equal(t, "true", vars[1].(map[string]any)["value"], "an expanded value stays a string")
	assert.Empty(t, vars[2].(map[string]any)["value"])
	assert.Equal(t, "dr-credential", vars[3].(map[string]any)["source"],
		"a reference expanded into credential shorthand compiles like written shorthand")
	assert.Equal(t, "68f0cccc0000000000000003", vars[3].(map[string]any)["drCredentialId"])
	assert.Equal(t, "literal$", vars[4].(map[string]any)["value"])

	require.Len(t, compiled.CredentialRefs, 1)
	assert.Equal(t, "SECRET", compiled.CredentialRefs[0].EnvName)
}

func TestExpandEnv_ReportsEveryUnsetVariableWithItsLine(t *testing.T) {
	m, err := Parse([]byte(expandManifest), "")
	require.NoError(t, err)

	err = m.ExpandEnv(lookupFrom(map[string]string{"ENABLED": "true", "CRED_ID": "x"}))

	var validation *ValidationError

	require.ErrorAs(t, err, &validation)
	require.Len(t, validation.Errors, 2)
	assert.Equal(t, FieldError{
		Path: "useCaseId",
		Line: 3,
		Msg:  "environment variable USE_CASE_ID is not set: set it, or write ${USE_CASE_ID:-} to allow it to be empty",
	}, validation.Errors[0])
	assert.Equal(t, "artifact.spec.containerGroups[0].containers[0].environmentVars[0].value",
		validation.Errors[1].Path)
	assert.Equal(t, 16, validation.Errors[1].Line)
}

func TestExpandEnv_LeavesTheFileAlone(t *testing.T) {
	dir := t.TempDir()
	path := writeManifest(t, dir, expandManifest)

	m, err := Load(path)
	require.NoError(t, err)
	require.NoError(t, m.ExpandEnv(lookupFrom(map[string]string{
		"USE_CASE_ID": "uc1", "MEMORY_SPACE_ID": "ms1", "ENABLED": "1", "CRED_ID": "c",
	})))
	require.NoError(t, WriteWorkloadID(path, "68b0aaaa0000000000000001"))

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Contains(t, string(data), "useCaseId: $USE_CASE_ID")
	assert.Contains(t, string(data), "value: $MEMORY_SPACE_ID")
}

func TestExpandEnv_AliasedValueIsExpandedOnce(t *testing.T) {
	content := `name: my-app
artifact:
  name: a
  spec:
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            imageUri: nginx:latest
            environmentVars:
              - name: A
                value: &shared $$HOME
              - name: B
                value: *shared
`
	m, err := Parse([]byte(content), "")
	require.NoError(t, err)
	require.NoError(t, m.ExpandEnv(lookupFrom(map[string]string{"HOME": "/should/not/appear"})))

	compiled, err := m.Compile()
	require.NoError(t, err)
	assert.NotContains(t, string(compiled.Payload), "/should/not/appear")
	assert.Contains(t, string(compiled.Payload), `"value":"$HOME"`)
}
