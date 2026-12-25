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
	"errors"
	"os"

	"github.com/datarobot/cli/internal/auth"
	"github.com/datarobot/cli/internal/cli"
	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/features"
	"github.com/datarobot/cli/internal/log"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/spf13/cobra"
)

func RunE(cmd *cobra.Command, args []string) error { //nolint: cyclop
	// short-circuit if skip-auth is enabled. This allows users to avoid login prompts
	// when authentication is intentionally disabled, say if the user is offline, or in
	// a CI/CD environment, or in a script.
	if viperx.GetBool(config.SkipAuthKey) {
		log.Error(errors.New("Login has been disabled via the '--skip-auth' flag."))

		return cli.ErrSilent
	}

	if err := refuseGatedOAuth(cmd); err != nil {
		log.Error(err)

		return cli.ErrSilent
	}

	timeout, _ := cmd.Flags().GetDuration("timeout")
	if timeout < 0 {
		log.Errorf("--timeout must be zero or positive, got %s", timeout)

		return cli.ErrSilent
	}

	var url string
	if len(args) > 0 {
		url = args[0]
	}

	if url != "" {
		if err := config.SetURLToConfig(url); err != nil {
			log.Error(err.Error())

			return cli.ErrSilent
		}
	}

	datarobotHost := auth.GetBaseURLOrAsk()
	if datarobotHost == "" {
		log.Info("💡 To set your DataRobot URL, run 'dr auth set-url'.")

		return cli.ErrSilent
	}

	token, err := config.GetAPIKey(context.Background())
	if errors.Is(err, context.DeadlineExceeded) {
		log.Errorf("Connection to %s timed out. Check your network and try again.", datarobotHost)

		return cli.ErrSilent
	}

	// If they explicitly ran 'dr auth login', just authenticate them
	if token != "" {
		log.Info("Re-authenticating with DataRobot...")
	} else {
		log.Warn("No valid API key found. Retrieving a new one...")
	}

	log.Info("💡 To change your DataRobot URL, run 'dr auth set-url'.")

	// Clear existing token and get new one
	viperx.Set(config.DataRobotAPIKey, "")

	noBrowser, _ := cmd.Flags().GetBool("no-browser")

	clientID, err := oauthClientID(cmd)
	if err != nil {
		log.Error(err)

		return cli.ErrSilent
	}

	opts := auth.LoginOptions{
		NoBrowser:  noBrowser,
		Timeout:    timeout,
		JSONOutput: outputformat.GetFormat(cmd) == outputformat.OutputFormatJSON,
	}

	err = auth.SignIn(cmd.Context(), datarobotHost, clientID, opts)
	if err != nil {
		cmd.SilenceUsage = true

		if errors.Is(err, auth.ErrLoginTimedOut) {
			auth.FprintLoginTimeoutHelp(os.Stderr)

			return cli.ErrSilent
		}

		log.Error(err)

		// The login flow already reported the failure; do not print it again.
		return cli.ErrSilent
	}

	if viperx.GetString(config.DataRobotAPIKey) == "" {
		return nil
	}

	// The write succeeded or the error is returned; on success the single
	// save notice names the profile and the config file the credentials
	// landed in.
	err = auth.WriteConfigFileAndAnnounce(cmd)
	if err != nil {
		log.Error(err)

		cmd.SilenceUsage = true

		return cli.ErrSilent
	}

	return nil
}

const (
	oauthFlag         = config.OAuthModeKey
	oauthClientIDFlag = "oauth-client-id"
)

// oauthClientID returns the OAuth client to sign in as, or "" for an API key.
// Only --oauth or DATAROBOT_CLI_OAUTH picks OAuth: a session stored in the
// profile does not. The client is --oauth-client-id, else what
// config.RequestedOAuthClientID picks. While the oauth-login gate is off, any
// of --oauth, --oauth-client-id and DATAROBOT_CLI_OAUTH is refused with the
// gate hint rather than ignored: the sign-in would otherwise quietly fall back
// to an API key, which an install without API keys cannot issue.
func oauthClientID(cmd *cobra.Command) (string, error) {
	if err := refuseGatedOAuth(cmd); err != nil {
		return "", err
	}

	useOAuth, _ := cmd.Flags().GetBool(oauthFlag)
	useOAuth = useOAuth || viperx.GetBool(config.OAuthModeKey)

	if !features.Enabled(features.GateOAuthLogin) {
		return "", nil
	}

	if !useOAuth {
		if cmd.Flags().Changed(oauthClientIDFlag) {
			return "", errors.New("--oauth-client-id needs --oauth")
		}

		return "", nil
	}

	if cmd.Flags().Changed(oauthClientIDFlag) {
		clientID, _ := cmd.Flags().GetString(oauthClientIDFlag)
		if clientID == "" {
			return "", errors.New("--oauth-client-id must not be empty")
		}

		return clientID, nil
	}

	return config.RequestedOAuthClientID(true), nil
}

const baseDescription = `Log in to DataRobot by authorizing the CLI in your browser.

This command will:
  1. Open your default browser.
  2. Redirect you to the DataRobot login page.
  3. Securely store your API key for future CLI operations.

If the browser cannot be opened, the CLI prints a link to open yourself. Pass
--no-browser to skip the browser launch entirely, which is useful over SSH.`

const oauthDescription = `

On installs that issue no API keys, such as the Agent Runtime Grid, pass
--oauth. The CLI then signs in with OAuth as the client named by
--oauth-client-id and refreshes its token on its own. Without --oauth, login
gets an API key, also on a profile that used OAuth before.`

// longDescription is the long help. It describes --oauth only while the
// oauth-login gate is on, so a hidden flag is not documented.
func longDescription() string {
	if features.Enabled(features.GateOAuthLogin) {
		return baseDescription + oauthDescription
	}

	return baseDescription
}

// refuseGatedOAuth returns the gate hint when the oauth-login gate is off and
// the user asked for the OAuth sign-in by flag or by DATAROBOT_CLI_OAUTH. RunE
// calls it first, so the refusal comes before any prompt or network call.
func refuseGatedOAuth(cmd *cobra.Command) error {
	if features.Enabled(features.GateOAuthLogin) {
		return nil
	}

	useOAuth, _ := cmd.Flags().GetBool(oauthFlag)

	if useOAuth || viperx.GetBool(config.OAuthModeKey) || cmd.Flags().Changed(oauthClientIDFlag) {
		return &features.GatedFeatureError{Feature: "OAuth sign-in", Gate: features.GateOAuthLogin}
	}

	return nil
}

func Cmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "login [url]",
		Short:         "🔐 Log in to DataRobot in your browser.",
		Long:          longDescription(),
		SilenceErrors: true,
		SilenceUsage:  true,
		RunE:          RunE,
		Annotations: map[string]string{
			// login is expected to create a not-yet-existing --profile.
			config.ProfileCreateAnnotationKey: "true",
		},
	}

	// Read directly from cobra rather than binding to viper: this is a transient
	// per-invocation flag and must never be persisted to drconfig.yaml.
	cmd.Flags().Bool("no-browser", false, "print the login link instead of opening a browser")
	cmd.Flags().Duration("timeout", 0, "how long to wait for the browser callback (default 5m)")
	cmd.Flags().Bool(oauthFlag, false,
		"sign in with OAuth instead of getting an API key, on installs without API keys such as the Agent Runtime Grid (env DATAROBOT_CLI_OAUTH)")
	cmd.Flags().String(oauthClientIDFlag, "",
		"the OAuth client to sign in as (default dr-cli, env DATAROBOT_CLI_OAUTH_CLIENT_ID); needs --oauth")

	// The flags stay registered while the gate is off, hidden, so that using one
	// reaches the gate hint in oauthClientID instead of cobra's "unknown flag".
	// The gate is read here, at tree-build time, like a command annotation.
	if !features.Enabled(features.GateOAuthLogin) {
		_ = cmd.Flags().MarkHidden(oauthFlag)
		_ = cmd.Flags().MarkHidden(oauthClientIDFlag)
	}

	return cmd
}
