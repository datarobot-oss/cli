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

package check

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/datarobot/cli/internal/auth"
	"github.com/datarobot/cli/internal/cli"
	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/envbuilder"
	"github.com/datarobot/cli/internal/repo"
	"github.com/datarobot/cli/tui"
	"github.com/spf13/cobra"
)

// checkCLICredentials evaluates the env-var credentials, then the config-file
// credentials for the selected profile. ctx must be the command's context: it
// is what lets Ctrl-C abort the in-flight verification request instead of
// waiting out the request timeout (see the callers in RunE).
func checkCLICredentials(ctx context.Context, w io.Writer) bool {
	allValid := true

	// Check environment variables first (same pattern as EnsureAuthenticated)
	creds, err := auth.VerifyEnvCredentials(ctx)
	if err == nil {
		fmt.Fprintln(w, tui.BaseTextStyle.Render("✅ Environment variable authentication is valid."))

		return true
	}

	// If env vars were set but invalid, report the error. Unlike
	// EnsureAuthenticated this deliberately skips the "not falling back to
	// the stored credentials" line: check evaluates the stored credentials itself
	// right below and reports that result on its own.
	if !errors.Is(err, auth.ErrEnvCredentialsNotSet) {
		auth.ReportEnvCredentialsError(w, creds, err)

		return false
	}

	// Fall back to config file credentials. Name the selection being checked:
	// an omitted selection evaluates the root-level credentials, an explicit
	// one evaluates that profile's own section, and the recovery commands
	// below must retrace it.
	checked := config.SelectedCredentialsDescription()
	profileFlag := config.SelectedProfileFlagSuffix()

	fmt.Fprintln(w, tui.BaseTextStyle.Render("Checking "+checked+" stored in the CLI config."))

	datarobotHost := config.GetBaseURL()
	if datarobotHost == "" {
		fmt.Fprintln(w, tui.BaseTextStyle.Render("❌ No DataRobot URL configured for "+checked+"."))
		fmt.Fprint(w, tui.BaseTextStyle.Render("Run "))
		fmt.Fprint(w, tui.InfoStyle.Render("dr auth set-url"+profileFlag))
		fmt.Fprintln(w, tui.BaseTextStyle.Render(" to configure your DataRobot URL."))

		allValid = false
	}

	_, err = config.GetAPIKey(ctx)
	if err != nil {
		// An absent stored token is a fresh install, not a verdict, so keep the login advice (as EnsureAuthenticated does).
		if viperx.GetString(config.DataRobotAPIKey) == "" ||
			!auth.ReportUnjudged(w, viperx.GetString(config.DataRobotURL), auth.StoredEndpointName, err) {
			fmt.Fprintln(w, tui.BaseTextStyle.Render("❌ No valid API key found in CLI config for "+checked+"."))
			fmt.Fprint(w, tui.BaseTextStyle.Render("Run "))
			fmt.Fprint(w, tui.InfoStyle.Render("dr auth login"+profileFlag))
			fmt.Fprintln(w, tui.BaseTextStyle.Render(" to authenticate."))
		}

		allValid = false
	} else {
		fmt.Fprintln(w, tui.BaseTextStyle.Render("✅ CLI authentication is valid."))
	}

	return allValid
}

func printDotenvMissingError(w io.Writer) {
	fmt.Fprintln(w, tui.BaseTextStyle.Render("⚠️ No '.env' file found in repository."))
	fmt.Fprint(w, tui.BaseTextStyle.Render("Run "))
	fmt.Fprint(w, tui.InfoStyle.Render("dr start"))
	fmt.Fprint(w, tui.BaseTextStyle.Render(" or "))
	fmt.Fprint(w, tui.InfoStyle.Render("dr dotenv setup"))
	fmt.Fprintln(w, tui.BaseTextStyle.Render(" to create one."))
}

func printDotenvReadError(w io.Writer) {
	fmt.Fprintln(w, tui.BaseTextStyle.Render("❌ Failed to read '.env' file."))
	fmt.Fprint(w, tui.BaseTextStyle.Render("Run "))
	fmt.Fprint(w, tui.InfoStyle.Render("dr start"))
	fmt.Fprint(w, tui.BaseTextStyle.Render(" or "))
	fmt.Fprint(w, tui.InfoStyle.Render("dr dotenv setup"))
	fmt.Fprintln(w, tui.BaseTextStyle.Render(" to create one."))
}

func printMissingEnvVarError(w io.Writer, varName string) {
	fmt.Fprintln(w, tui.BaseTextStyle.Render(fmt.Sprintf("⚠️ No %s found in '.env'.", varName)))
	fmt.Fprint(w, tui.BaseTextStyle.Render("Run "))
	fmt.Fprint(w, tui.InfoStyle.Render("dr start"))
	fmt.Fprint(w, tui.BaseTextStyle.Render(" or "))
	fmt.Fprint(w, tui.InfoStyle.Render("dr dotenv setup"))
	fmt.Fprintln(w, tui.BaseTextStyle.Render(" to configure the '.env' file."))
}

func extractDotenvVars(dotenvPath string) (string, string, error) {
	fileContents, readErr := os.ReadFile(dotenvPath)
	if readErr != nil {
		return "", "", readErr
	}

	lines := make([]string, 0)

	for _, line := range strings.Split(string(fileContents), "\n") {
		lines = append(lines, line+"\n")
	}

	variables := envbuilder.ParseVariablesOnly(lines)

	var dotenvToken, dotenvEndpoint string

	for _, v := range variables {
		if v.Name == "DATAROBOT_API_TOKEN" {
			dotenvToken = v.Value
		}

		if v.Name == "DATAROBOT_ENDPOINT" {
			dotenvEndpoint = v.Value
		}
	}

	return dotenvToken, dotenvEndpoint, nil
}

func verifyDotenvToken(ctx context.Context, w io.Writer, dotenvEndpoint, dotenvToken string) bool {
	if _, err := config.SchemeHostOnly(dotenvEndpoint); err != nil {
		fmt.Fprintln(w, tui.BaseTextStyle.Render("❌ Invalid DATAROBOT_ENDPOINT in '.env'."))
		fmt.Fprint(w, tui.BaseTextStyle.Render("Run "))
		fmt.Fprint(w, tui.InfoStyle.Render("dr dotenv update"))
		fmt.Fprintln(w, tui.BaseTextStyle.Render(" to fix the configuration."))

		return false
	}

	err := config.VerifyToken(ctx, dotenvEndpoint, dotenvToken)
	if err != nil {
		// ReportUnjudged handles timeout, unreachable, and non-401 statuses; only a real 401 needs the dotenv-update advice.
		if !auth.ReportUnjudged(w, dotenvEndpoint, "DATAROBOT_ENDPOINT in '.env'", err) {
			fmt.Fprintln(w, tui.BaseTextStyle.Render("❌ DATAROBOT_API_TOKEN in '.env' is invalid or expired."))
			fmt.Fprint(w, tui.BaseTextStyle.Render("Run "))
			fmt.Fprint(w, tui.InfoStyle.Render("dr dotenv update"))
			fmt.Fprintln(w, tui.BaseTextStyle.Render(" to refresh credentials."))
		}

		return false
	}

	return true
}

func checkDotenvCredentials(ctx context.Context, w io.Writer, repoRoot string) bool {
	dotenvPath := filepath.Join(repoRoot, ".env")

	_, statErr := os.Stat(dotenvPath)
	if statErr != nil {
		printDotenvMissingError(w)

		return false
	}

	dotenvToken, dotenvEndpoint, err := extractDotenvVars(dotenvPath)
	if err != nil {
		printDotenvReadError(w)

		return false
	}

	if dotenvToken == "" {
		printMissingEnvVarError(w, "DATAROBOT_API_TOKEN")

		return false
	}

	if dotenvEndpoint == "" {
		printMissingEnvVarError(w, "DATAROBOT_ENDPOINT")

		return false
	}

	if !verifyDotenvToken(ctx, w, dotenvEndpoint, dotenvToken) {
		return false
	}

	fmt.Fprintln(w, tui.BaseTextStyle.Render("✅ '.env' credentials are valid."))

	return true
}

func RunE(cmd *cobra.Command, _ []string) error {
	// The signal-cancelled context main.go built. Every verification request
	// below must carry it, or Ctrl-C cannot abort an unreachable endpoint's
	// request and the command hangs out its timeout instead.
	ctx := cmd.Context()

	// Check .env credentials if in a repo
	// If not, check the CLI credentials only
	repoRoot, err := repo.FindRepoRoot()
	if err != nil {
		if checkCLICredentials(ctx, os.Stdout) {
			return nil
		}

		return cli.ErrSilent
	}

	if checkDotenvCredentials(ctx, os.Stdout, repoRoot) {
		return nil
	}

	if ctx.Err() != nil {
		// Ctrl-C struck during the '.env' leg: the remaining credentials leg
		// would only re-report the same cancellation. Let the interrupt exit
		// path in main report it instead of a second "Interrupted." line.
		return cli.ErrSilent
	}

	if checkCLICredentials(ctx, os.Stdout) {
		return nil
	}

	return cli.ErrSilent
}

func Cmd() *cobra.Command {
	return &cobra.Command{
		Use:           "check",
		Short:         "✅ Check if DataRobot credentials are valid",
		SilenceErrors: true,
		SilenceUsage:  true,
		Long: `Verify that your DataRobot credentials are properly configured and valid.

If you're in a project directory with a '.env' file, this will check those credentials.`,
		RunE: RunE,
	}
}
