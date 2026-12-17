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

package selffeatures

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/datarobot/cli/internal/features"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clearGateEnv unsets every registered gate's variable so a developer shell
// that exports one cannot change the expected status.
func clearGateEnv(t *testing.T) {
	t.Helper()

	for _, g := range features.AllGates() {
		t.Setenv(features.EnvVarName(g.Name), "")
	}
}

func runFeaturesCmd(t *testing.T, args ...string) (string, string) {
	t.Helper()

	cmd := Cmd()

	outBuf := new(bytes.Buffer)
	errBuf := new(bytes.Buffer)

	cmd.SetOut(outBuf)
	cmd.SetErr(errBuf)
	cmd.SetArgs(args)

	require.NoError(t, cmd.Execute())

	return outBuf.String(), errBuf.String()
}

// rowFor returns the table line that starts with the given name cell.
func rowFor(t *testing.T, output, name string) string {
	t.Helper()

	for _, line := range strings.Split(output, "\n") {
		cells := strings.Split(line, "│")
		if len(cells) > 1 && strings.TrimSpace(cells[1]) == name {
			return line
		}
	}

	require.Failf(t, "row not found", "no table row for %q in:\n%s", name, output)

	return ""
}

func TestFeaturesTextListsEveryGate(t *testing.T) {
	clearGateEnv(t)

	out, errOut := runFeaturesCmd(t)
	out = ansi.Strip(out)

	assert.Empty(t, errOut)
	assert.Contains(t, out, "Feature gates")

	for _, header := range []string{"NAME", "STAGE", "SINCE", "STATUS", "ENABLE WITH", "DESCRIPTION"} {
		assert.Contains(t, out, header)
	}

	for _, g := range features.AllGates() {
		row := rowFor(t, out, g.Name)

		assert.Contains(t, row, string(g.Stage))
		assert.Contains(t, row, g.Since)
		assert.Contains(t, row, features.EnvVarName(g.Name)+"=true")
		assert.Contains(t, row, g.Description)
		assert.Contains(t, row, statusDisabled)
	}
}

// registeredGateNames returns the first n registered gate names, so tests
// stay valid as individual gates graduate.
func registeredGateNames(t *testing.T, n int) []string {
	t.Helper()

	all := features.AllGates()
	require.GreaterOrEqual(t, len(all), n, "test needs at least %d registered gates", n)

	names := make([]string, n)
	for i := range names {
		names[i] = all[i].Name
	}

	return names
}

func TestFeaturesStatusFollowsEnv(t *testing.T) {
	clearGateEnv(t)

	enabled := registeredGateNames(t, 2)

	t.Setenv(features.EnvVarName(enabled[0]), "true")
	t.Setenv(features.EnvVarName(enabled[1]), "1")

	out, _ := runFeaturesCmd(t)
	out = ansi.Strip(out)

	for _, g := range features.AllGates() {
		want := statusDisabled
		if g.Name == enabled[0] || g.Name == enabled[1] {
			want = statusEnabled
		}

		assert.Contains(t, rowFor(t, out, g.Name), want, "gate %s", g.Name)
	}
}

func TestFeaturesTextListsGraduatedGates(t *testing.T) {
	clearGateEnv(t)

	out, _ := runFeaturesCmd(t)
	out = ansi.Strip(out)

	graduatedAt := strings.Index(out, "Graduated (no longer needed)")
	require.NotEqual(t, -1, graduatedAt, "graduated section heading missing")

	graduatedSection := out[graduatedAt:]

	for _, tomb := range features.AllTombstones() {
		row := rowFor(t, graduatedSection, tomb.Name)

		assert.Contains(t, row, tomb.GraduatedIn)
		assert.NotContains(t, row, "DATAROBOT_CLI_FEATURE_", "graduated rows must not suggest an env var")
	}

	// Graduated gates are not listed as active gates.
	activeSection := out[:graduatedAt]
	for _, tomb := range features.AllTombstones() {
		for _, line := range strings.Split(activeSection, "\n") {
			cells := strings.Split(line, "│")
			if len(cells) > 1 {
				assert.NotEqual(t, tomb.Name, strings.TrimSpace(cells[1]))
			}
		}
	}
}

func TestFeaturesJSONIsPureAndComplete(t *testing.T) {
	clearGateEnv(t)

	enabled := registeredGateNames(t, 1)[0]

	t.Setenv(features.EnvVarName(enabled), "true")

	out, errOut := runFeaturesCmd(t, "--output-format", "json")

	assert.Empty(t, errOut)

	// The whole of stdout must be exactly one JSON object.
	dec := json.NewDecoder(strings.NewReader(out))

	var payload struct {
		Gates     []GateOutput      `json:"gates"`
		Graduated []GraduatedOutput `json:"graduated"`
	}

	require.NoError(t, dec.Decode(&payload))
	assert.False(t, dec.More(), "stdout must hold a single JSON value")

	require.Len(t, payload.Gates, len(features.AllGates()))
	require.Len(t, payload.Graduated, len(features.AllTombstones()))

	for i, g := range features.AllGates() {
		got := payload.Gates[i]

		assert.Equal(t, g.Name, got.Name)
		assert.Equal(t, string(g.Stage), got.Stage)
		assert.Equal(t, g.Since, got.Since)
		assert.Equal(t, features.EnvVarName(g.Name), got.EnvVar)
		assert.Equal(t, g.Description, got.Description)
		assert.Equal(t, g.Name == enabled, got.Enabled, "gate %s", g.Name)
	}

	for i, tomb := range features.AllTombstones() {
		assert.Equal(t, tomb.Name, payload.Graduated[i].Name)
		assert.Equal(t, tomb.GraduatedIn, payload.Graduated[i].GraduatedIn)
		assert.Equal(t, tomb.Note, payload.Graduated[i].Note)
	}
}

func TestFeaturesJSONUsesCamelCaseKeys(t *testing.T) {
	clearGateEnv(t)

	out, _ := runFeaturesCmd(t, "--output-format", "json")

	var raw map[string][]map[string]any

	require.NoError(t, json.Unmarshal([]byte(out), &raw))
	require.NotEmpty(t, raw["gates"])
	require.NotEmpty(t, raw["graduated"])

	assert.Contains(t, raw["gates"][0], "envVar")
	assert.Contains(t, raw["gates"][0], "enabled")
	assert.Contains(t, raw["graduated"][0], "graduatedIn")
}

func TestFeaturesRejectsArgs(t *testing.T) {
	cmd := Cmd()

	cmd.SetOut(new(bytes.Buffer))
	cmd.SetErr(new(bytes.Buffer))
	cmd.SetArgs([]string{"enclave"})

	require.Error(t, cmd.Execute())
}

func TestRenderFitsTerminalWidth(t *testing.T) {
	clearGateEnv(t)

	gates := gateOutputs()
	graduated := graduatedOutputs()

	for _, width := range []int{60, 80, 100, 120, 160} {
		out := ansi.Strip(render(gates, graduated, width))

		for _, line := range strings.Split(out, "\n") {
			assert.LessOrEqual(t, lipgloss.Width(line), width, "width %d, line %q", width, line)
		}

		// Every env var must stay whole on one line so it can be read and pasted.
		for _, g := range gates {
			assert.Contains(t, out, g.EnvVar+"=true", "width %d", width)
		}

		for _, tomb := range graduated {
			assert.Contains(t, out, tomb.Name, "width %d", width)
		}
	}
}

func TestRenderNarrowTerminalUsesList(t *testing.T) {
	clearGateEnv(t)

	names := registeredGateNames(t, 2)

	t.Setenv(features.EnvVarName(names[0]), "true")

	out := ansi.Strip(render(gateOutputs(), nil, 80))

	assert.NotContains(t, out, "ENABLE WITH", "an 80-column terminal gets the list, not the table")
	assert.Contains(t, out, names[0]+"  "+statusEnabled)
	assert.Contains(t, out, "Enable with: "+features.EnvVarName(names[1])+"=true")
}

func TestRenderWideTerminalKeepsTable(t *testing.T) {
	clearGateEnv(t)

	out := ansi.Strip(render(gateOutputs(), nil, 140))

	assert.Contains(t, out, "ENABLE WITH")
	name := registeredGateNames(t, 1)[0]

	assert.Contains(t, rowFor(t, out, name), features.EnvVarName(name)+"=true")
}

func TestRenderEmptySections(t *testing.T) {
	out := ansi.Strip(render(nil, nil, 0))

	assert.Contains(t, out, "No feature gates are registered")
	assert.Contains(t, out, "No feature gates have graduated")
}

func TestRenderDocsColumnOnlyWhenADocsURLExists(t *testing.T) {
	gates := []GateOutput{{Name: "a", Stage: "alpha", Since: "v1.0.0", EnvVar: "X", Description: "d"}}

	assert.NotContains(t, ansi.Strip(render(gates, nil, 0)), "DOCS")

	gates[0].DocsURL = "https://example.com/docs"
	out := ansi.Strip(render(gates, nil, 0))

	assert.Contains(t, out, "DOCS")
	assert.Contains(t, out, "https://example.com/docs")

	gates[0].Description = strings.Repeat("long description ", 10)
	narrow := ansi.Strip(render(gates, nil, 60))

	assert.Contains(t, narrow, "Docs:        https://example.com/docs")
}
