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

package envflag

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newCmd(t *testing.T, args ...string) *cobra.Command {
	t.Helper()

	cmd := &cobra.Command{Use: "x", Run: func(*cobra.Command, []string) {}}
	Add(cmd)
	cmd.SetArgs(args)
	require.NoError(t, cmd.Execute())

	return cmd
}

func TestGet_IsTheDefaultEnvironmentWhenNothingIsSet(t *testing.T) {
	t.Setenv("DATAROBOT_CLI_WORKLOAD_ENV", "")

	got, err := Get(newCmd(t))

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestGet_ReadsTheVariableWhenThereIsNoFlag(t *testing.T) {
	t.Setenv("DATAROBOT_CLI_WORKLOAD_ENV", "prod")

	got, err := Get(newCmd(t))

	require.NoError(t, err)
	assert.Equal(t, "prod", got)
}

func TestGet_FlagWinsOverTheVariable(t *testing.T) {
	t.Setenv("DATAROBOT_CLI_WORKLOAD_ENV", "prod")

	got, err := Get(newCmd(t, "--env", "staging"))

	require.NoError(t, err)
	assert.Equal(t, "staging", got)
}

func TestGet_RefusesAnInvalidVariableValue(t *testing.T) {
	t.Setenv("DATAROBOT_CLI_WORKLOAD_ENV", "Bad Name")

	_, err := Get(newCmd(t))

	assert.ErrorContains(t, err, `invalid environment name "Bad Name"`)
}

func TestGet_RefusesDefaultAndNamesTheFlagAndTheVariable(t *testing.T) {
	t.Setenv("DATAROBOT_CLI_WORKLOAD_ENV", "default")

	_, err := Get(newCmd(t))

	require.ErrorContains(t, err, `environment name "default" is reserved for .datarobot.yaml`)
	require.ErrorContains(t, err, "omit --env")
	require.ErrorContains(t, err, "unset DATAROBOT_CLI_WORKLOAD_ENV")
}

func TestGetFlag_IgnoresTheVariable(t *testing.T) {
	t.Setenv("DATAROBOT_CLI_WORKLOAD_ENV", "prod")

	got, err := GetFlag(newCmd(t))

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestGetFlag_ReadsTheFlag(t *testing.T) {
	t.Setenv("DATAROBOT_CLI_WORKLOAD_ENV", "prod")

	got, err := GetFlag(newCmd(t, "--env", "staging"))

	require.NoError(t, err)
	assert.Equal(t, "staging", got)
}

func TestGetFlag_RefusesAnInvalidName(t *testing.T) {
	_, err := GetFlag(newCmd(t, "--env", "../x"))

	assert.ErrorContains(t, err, `invalid environment name "../x"`)
}
