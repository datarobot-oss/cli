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

package login

import (
	"context"
	"io"
	"os"
	"testing"

	"github.com/datarobot/cli/internal/cli"
	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/testutil"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRunE_SkipAuthReturnsErrSilent covers the --skip-auth short circuit, the one
// login failure path that needs no network or config access. RunE logs the reason
// itself, so it must return cli.ErrSilent; a plain error would have executeRoot print
// the same thing again (CFX-6924).
func TestRunE_SkipAuthReturnsErrSilent(t *testing.T) {
	viperx.Set(config.SkipAuthKey, true)
	t.Cleanup(func() { viperx.Set(config.SkipAuthKey, false) })

	err := RunE(&cobra.Command{}, nil)

	require.Error(t, err)
	assert.ErrorIs(t, err, cli.ErrSilent,
		"the reason is already logged, so the error must not be printed again")
}

// TestCmd_SilenceErrors documents that the command still opts out of cobra's
// printing. Reporting is centralized in executeRoot via cmd.ReportError, which honours
// cli.ErrSilent; this flag keeps cobra from adding a line of its own.
func TestCmd_SilenceErrors(t *testing.T) {
	assert.True(t, Cmd().SilenceErrors)
}

// newLoginCmd returns a login command aimed at a dead endpoint, with no browser
// and the given --timeout.
func newLoginCmd(t *testing.T, timeout string) *cobra.Command {
	t.Helper()

	testutil.SetTestHomeDir(t, t.TempDir())
	t.Setenv("DATAROBOT_ENDPOINT", "")
	t.Setenv("DATAROBOT_API_TOKEN", "")

	viperx.Reset()
	t.Cleanup(viperx.Reset)
	viperx.Set(config.DataRobotURL, "https://nonexistent.invalid")

	cmd := Cmd()
	cmd.SetContext(context.Background())
	require.NoError(t, cmd.Flags().Set("no-browser", "true"))
	require.NoError(t, cmd.Flags().Set("timeout", timeout))

	return cmd
}

func TestCmd_HasTimeoutFlag(t *testing.T) {
	f := Cmd().Flags().Lookup("timeout")

	require.NotNil(t, f, "dr auth login must expose --timeout")
	assert.Equal(t, "0s", f.DefValue, "zero default means DefaultLoginTimeout applies")
}

func TestRunE_TimeoutPrintsHelpAndReturnsSilent(t *testing.T) {
	cmd := newLoginCmd(t, "50ms")

	oldStderr := os.Stderr
	rErr, wErr, err := os.Pipe()
	require.NoError(t, err)

	os.Stderr = wErr

	runErr := RunE(cmd, nil)

	require.NoError(t, wErr.Close())

	os.Stderr = oldStderr

	stderr, _ := io.ReadAll(rErr)

	require.ErrorIs(t, runErr, cli.ErrSilent, "a timeout returns the silent sentinel, not the raw error")
	assert.Contains(t, string(stderr), "authorization came back", "the recovery help must reach stderr")
}

func TestRunE_RejectsNegativeTimeout(t *testing.T) {
	err := RunE(newLoginCmd(t, "-1s"), nil)

	assert.ErrorIs(t, err, cli.ErrSilent, "a negative --timeout is rejected before the browser flow starts")
}

func TestOAuthClientID(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		env     map[string]string
		want    string
		wantErr string
	}{
		{name: "API key by default", want: ""},
		{name: "oauth uses the default client", args: []string{"--oauth"}, want: "dr-cli"},
		{name: "oauth with a client", args: []string{"--oauth", "--oauth-client-id", "acme-cli"}, want: "acme-cli"},
		{name: "client without oauth", args: []string{"--oauth-client-id", "acme-cli"}, wantErr: "needs --oauth"},
		{name: "empty client", args: []string{"--oauth", "--oauth-client-id", ""}, wantErr: "must not be empty"},
		{name: "env picks oauth", env: map[string]string{"DATAROBOT_CLI_OAUTH": "true"}, want: "dr-cli"},
		{
			name: "env names the client",
			env:  map[string]string{"DATAROBOT_CLI_OAUTH": "true", "DATAROBOT_CLI_OAUTH_CLIENT_ID": "acme-cli"},
			want: "acme-cli",
		},
		{
			name: "flag beats env client",
			args: []string{"--oauth-client-id", "flag-cli"},
			env:  map[string]string{"DATAROBOT_CLI_OAUTH": "true", "DATAROBOT_CLI_OAUTH_CLIENT_ID": "acme-cli"},
			want: "flag-cli",
		},
		{name: "env client alone is not oauth", env: map[string]string{"DATAROBOT_CLI_OAUTH_CLIENT_ID": "acme-cli"}, want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viperx.Reset()
			t.Cleanup(viperx.Reset)

			for k, v := range tt.env {
				t.Setenv(k, v)
			}

			_ = viperx.BindEnv(config.OAuthModeKey, "DATAROBOT_CLI_OAUTH")
			_ = viperx.BindEnv(config.OAuthClientEnvKey, "DATAROBOT_CLI_OAUTH_CLIENT_ID")

			cmd := Cmd()
			require.NoError(t, cmd.Flags().Parse(tt.args))

			got, err := oauthClientID(cmd)

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)

				return
			}

			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}
