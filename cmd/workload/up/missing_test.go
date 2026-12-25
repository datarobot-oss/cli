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

package up

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/workload/up"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// answered is what the command's prompt handed back to the deploy.
type answered struct {
	choice up.MissingChoice
	env    string
}

// askDuringRun makes the stubbed deploy put the missing-workload question, as
// the real one does, for a manifest in dir.
func askDuringRun(t *testing.T, dir string) *answered {
	t.Helper()

	got := &answered{}
	prev := runFn

	runFn = func(_ context.Context, opts up.Options) (up.Result, error) {
		require.NotNil(t, opts.ChooseMissing)

		got.choice, got.env = opts.ChooseMissing("68b0c1d2e3f4a5b6c7d8e9f0", filepath.Join(dir, ".datarobot.yaml"))

		return deployed(), nil
	}

	t.Cleanup(func() { runFn = prev })

	return got
}

func withProfile(t *testing.T, name string) {
	t.Helper()

	viperx.Set(config.ProfileKey, name)
	t.Cleanup(func() { viperx.Set(config.ProfileKey, "") })
}

func TestCmd_MissingWorkloadChoices(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  answered
	}{
		{name: "new environment", input: "1\nqa\n", want: answered{choice: up.MissingNewEnv, env: "qa"}},
		{name: "replace", input: "2\n", want: answered{choice: up.MissingReplace}},
		{name: "cancel", input: "3\n", want: answered{choice: up.MissingCancel}},
		{name: "enter", input: "\n", want: answered{choice: up.MissingCancel}},
		{name: "closed stdin", input: "", want: answered{choice: up.MissingCancel}},
		{name: "unknown answer", input: "yes\n", want: answered{choice: up.MissingCancel}},
		{name: "no name and no profile", input: "1\n\n", want: answered{choice: up.MissingCancel}},
		{name: "choice without enter", input: "2", want: answered{choice: up.MissingCancel}},
		{name: "name without enter", input: "1\nqa", want: answered{choice: up.MissingCancel}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			onATerminal(t)
			withProfile(t, "")

			got := askDuringRun(t, t.TempDir())

			_, _, err := runCmdWithInput(t, tc.input)
			require.NoError(t, err)

			assert.Equal(t, tc.want, *got)
		})
	}
}

func TestCmd_MissingWorkloadQuestionNamesTheFileAndTheWorkload(t *testing.T) {
	onATerminal(t)

	askDuringRun(t, t.TempDir())

	_, stderr, err := runCmdWithInput(t, "3\n")
	require.NoError(t, err)

	plain := ansi.Strip(stderr)
	assert.Contains(t, plain, ".datarobot.yaml names workload 68b0c1d2e3f4a5b6c7d8e9f0")
	assert.Contains(t, plain, "? Choose [1-3] (default 3): ")
}

func TestCmd_MissingWorkloadSuggestsTheActiveProfileAsTheEnvironment(t *testing.T) {
	onATerminal(t)
	withProfile(t, "Staging")

	got := askDuringRun(t, t.TempDir())

	_, stderr, err := runCmdWithInput(t, "1\n\n")
	require.NoError(t, err)

	assert.Equal(t, answered{choice: up.MissingNewEnv, env: "staging"}, *got)
	assert.Contains(t, ansi.Strip(stderr), "? Environment name (default staging): ")
}

func TestCmd_MissingWorkloadSuggestsNoNameForAProfileThatCannotBeOne(t *testing.T) {
	cases := []struct {
		name    string
		profile string
		taken   string
	}{
		{name: "reserved name", profile: "default"},
		{name: "too long", profile: "a-profile-name-longer-than-32-chars"},
		{name: "file exists", profile: "staging", taken: ".datarobot.staging.yaml"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			onATerminal(t)
			withProfile(t, tc.profile)

			dir := t.TempDir()

			if tc.taken != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, tc.taken), []byte("name: app\n"), 0o600))
			}

			got := askDuringRun(t, dir)

			_, stderr, err := runCmdWithInput(t, "1\n\n")
			require.NoError(t, err)

			assert.Equal(t, answered{choice: up.MissingCancel}, *got)
			assert.Contains(t, ansi.Strip(stderr), "? Environment name (empty cancels): ")
		})
	}
}

func TestCmd_MissingWorkloadClosedStdinAtTheNameCancels(t *testing.T) {
	onATerminal(t)
	withProfile(t, "staging")

	got := askDuringRun(t, t.TempDir())

	_, _, err := runCmdWithInput(t, "1\n")
	require.NoError(t, err)

	assert.Equal(t, answered{choice: up.MissingCancel}, *got)
}

func TestCmd_MissingWorkloadIsNotAskedWithoutAPerson(t *testing.T) {
	cases := []struct {
		name     string
		terminal bool
		args     []string
	}{
		{name: "no terminal"},
		{name: "yes flag", terminal: true, args: []string{"--yes"}},
		{name: "json output", terminal: true, args: []string{"--output-format", "json"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.terminal {
				onATerminal(t)
			}

			seen := stubRun(t, deployed(), nil)

			_, _, err := runCmd(t, tc.args...)
			require.NoError(t, err)

			assert.Nil(t, seen.ChooseMissing)
		})
	}
}

func TestCmd_FollowUpsNameTheEnvironmentTheRunMovedTo(t *testing.T) {
	onATerminal(t)

	moved := deployed()
	moved.Environment = "qa"
	stubRun(t, moved, nil)

	_, stderr, err := runCmd(t)
	require.NoError(t, err)

	assert.Contains(t, ansi.Strip(stderr), "--env qa")
}

func TestCmd_ANewEnvironmentLeftUnfinishedPrintsNoEndpoint(t *testing.T) {
	stubRun(t, deployed(), up.ErrEnvCreated)

	stdout, _, err := runCmd(t)

	require.ErrorIs(t, err, up.ErrEnvCreated)
	assert.Empty(t, stdout)
}
