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

package dotenv

import (
	"fmt"
	"os"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/datarobot/cli/internal/auth"
	"github.com/datarobot/cli/internal/cli"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/envbuilder"
	"github.com/datarobot/cli/internal/log"
	"github.com/datarobot/cli/internal/repo"
	"github.com/datarobot/cli/internal/state"
	"github.com/datarobot/cli/internal/telemetry"
	"github.com/datarobot/cli/internal/workload/envflag"
	"github.com/datarobot/cli/tui"
	"github.com/spf13/cobra"
)

func Cmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "dotenv",
		GroupID: "core",
		Short:   "🔧 Environment configuration commands",
		Long: `Environment configuration commands for managing your application settings.

Manage your '.env' file and application configuration:
  • Edit environment variables interactively
  • Set up configuration with a guided wizard
  • Update DataRobot credentials automatically

🎯 Your '.env' file contains API keys, database connections, and other settings
   your application needs to run properly.`,
	}

	envflag.AddPersistent(cmd)

	cmd.AddCommand(
		EditCmd,
		SetupCmd,
		UpdateCmd,
		ValidateCmd,
	)

	return cmd
}

// authenticateIfEnvIsValid refuses a bad --env before the authentication
// pre-run can start a login.
func authenticateIfEnvIsValid(cmd *cobra.Command, args []string) error {
	if _, err := envflag.GetFlag(cmd); err != nil {
		return err
	}

	return auth.EnsureAuthenticatedE(cmd, args)
}

var EditCmd = &cobra.Command{
	Use:   "edit",
	Short: "📝 Edit '.env' file using built-in editor",

	RunE: func(cmd *cobra.Command, _ []string) error {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}

		env, err := envflag.GetFlag(cmd)
		if err != nil {
			return err
		}

		dotenvFile, discardSeed, err := dotenvPathForEdit(cwd, env)
		if err != nil {
			return err
		}

		defer discardSeed()

		dotenvFileLines, contents := readDotenvFile(dotenvFile)
		// Use ParseVariablesOnly to avoid auto-populating values during manual editing
		variables := envbuilder.ParseVariablesOnly(dotenvFileLines)

		// Default is editor screen but if we detect other Env Vars we'll potentially use wizard screen
		screen := editorScreen

		if repo.IsInRepo() {
			useWizard, err := handleExtraEnvVars(variables)
			if err != nil {
				return err
			}

			if useWizard {
				screen = wizardScreen
			}
		}

		m := Model{
			screen:     screen,
			DotenvFile: dotenvFile,
			variables:  variables,
			contents:   contents,
			SuccessCmd: tea.Quit,
		}
		_, err = tui.Run(m, tea.WithAltScreen(), tea.WithContext(cmd.Context()))

		return err
	},
}

var SetupCmd = &cobra.Command{
	Use:   "setup",
	Short: "🧙 Environment configuration wizard",
	Long: `Launch the interactive environment configuration wizard.

This wizard will help you:
  1. Review required environment variables
  2. Configure API keys and credentials
  3. Set up database connections (if needed)
  4. Validate your configuration

💡 Perfect for first-time setup or when adding new integrations.`,
	PreRunE: authenticateIfEnvIsValid,

	RunE: func(cmd *cobra.Command, _ []string) error {
		outputDir, _ := cmd.Flags().GetString("output")

		var repositoryRoot string

		var err error

		var isCustomOutput bool

		// If --output is provided, use it as the repository root without walking up the directory tree
		if outputDir != "" {
			repositoryRoot = outputDir
			isCustomOutput = true
		} else {
			repositoryRoot, err = ensureInRepo()
			if err != nil {
				return err
			}
		}

		env, err := envflag.GetFlag(cmd)
		if err != nil {
			return err
		}

		readFile, err := dotenvPath(repositoryRoot, env, false)
		if err != nil {
			return err
		}

		// Check if we should skip when .env exists and all required variables are set
		flagIfNeededSet, _ := cmd.Flags().GetBool("if-needed")
		if flagIfNeededSet {
			shouldSkipSetup, err := shouldSkipSetup(repositoryRoot, readFile)
			if err != nil {
				return err
			}

			if shouldSkipSetup {
				fmt.Println("Configuration already exists, skipping setup.")
				return nil
			}
		}

		dotenvFile, discardSeed, err := dotenvPathForEdit(repositoryRoot, env)
		if err != nil {
			return err
		}

		defer discardSeed()

		showAllPrompts, _ := cmd.Flags().GetBool("all")
		// Merge --yes and DATAROBOT_CLI_NON_INTERACTIVE via the shared helper so the
		// transient flag never leaks into viper.AllSettings().
		yes := cli.IsNonInteractive(cmd)

		// When --yes is set, run fully non-interactive setup without TUI
		if yes {
			if err := setupNonInteractive(repositoryRoot, dotenvFile); err != nil {
				return err
			}

			// Update state after successful completion (skip if custom output directory)
			if !isCustomOutput {
				_ = state.UpdateAfterDotenvSetup(repositoryRoot)
			}

			return nil
		}

		// Interactive mode: load variables and launch TUI
		// TODO: There's an inconsistency between validation and wizard variable loading:
		// - shouldSkipSetup uses ParseVariablesOnly (reads only .env file)
		// - ValidateEnvironment also checks OS environment variables (os.LookupEnv)
		// - But here we use VariablesFromLines which auto-populates from auth (setValue)
		//
		// This means:
		// 1. If validation passes (vars in .env or OS env), setup is skipped correctly
		// 2. If validation fails (vars missing), wizard runs but shows auto-populated values from auth
		//
		// This is probably acceptable UX (pre-fill makes wizard easier) but creates confusion
		// about what --if-needed is actually checking. Consider refactoring to be more consistent
		// or documenting the behavior more clearly in the flag description.
		dotenvFileLines, _ := readDotenvFile(dotenvFile)
		variables, contents := envbuilder.VariablesFromLines(dotenvFileLines)

		m := Model{
			DotenvFile:     dotenvFile,
			variables:      variables,
			contents:       contents,
			SuccessCmd:     tea.Quit,
			ShowAllPrompts: showAllPrompts,
		}

		needsPulumi, pulumiLoggedIn, needsPassphrase := CheckPulumiSetup(repositoryRoot, variables)
		m.ConfigureFromPulumiCheck(needsPulumi, pulumiLoggedIn, needsPassphrase, yes)

		finalModel, err := tui.Run(m, tea.WithAltScreen(), tea.WithContext(cmd.Context()))
		if err != nil {
			return err
		}

		// Check if the model has an error (e.g., from Pulumi login failure)
		// The model is wrapped by tui.Run(), so we need to unwrap it
		if m, ok := tui.Unwrap(finalModel).(Model); ok {
			if m.err != nil {
				return m.err
			}

			if m.pulumiModel != nil && m.pulumiModel.err != nil {
				return m.pulumiModel.err
			}
		}

		// Update state after successful completion (skip if custom output directory)
		if !isCustomOutput {
			_ = state.UpdateAfterDotenvSetup(repositoryRoot)
		}

		return nil
	},
}

func init() {
	SetupCmd.Flags().Bool("if-needed", false, "Only run setup if '.env' file doesn't exist or there are missing env vars.")
	SetupCmd.Flags().BoolP("all", "a", false, "Show all prompts including those with default values already set.")
	SetupCmd.Flags().BoolP(cli.YesFlagName, "y", false, "Skip interactive prompts and use defaults (useful for automation).")
	SetupCmd.Flags().StringP("output", "o", "", "Directory where the '.env' file should be written (defaults to repository root). This option skips the logic of finding the repository root.")
	SetupCmd.MarkFlagsMutuallyExclusive(cli.YesFlagName, "all")

	// Bind only the env var (DATAROBOT_CLI_NON_INTERACTIVE) to viper.
	// The --yes flag itself is read directly from cmd.Flags() in RunE so
	// that an explicit --yes does not leak into viper.AllSettings() and
	// get persisted to drconfig.yaml on subsequent config writes.
	_ = viperx.BindEnv(cli.YesFlagName, "DATAROBOT_CLI_NON_INTERACTIVE")

	telemetry.Track(SetupCmd)
	telemetry.Track(UpdateCmd)
	telemetry.Track(ValidateCmd)
}

// shouldSkipSetup checks if setup should be skipped when --if-needed flag is set.
// Returns true if .env file exists and all required variables are present in the
// .env file itself. OS environment variables are intentionally ignored for the
// skip decision so that an incomplete .env file still triggers the wizard.
func shouldSkipSetup(repositoryRoot, dotenvFile string) (bool, error) {
	if _, err := os.Stat(dotenvFile); err != nil {
		// .env doesn't exist, don't skip
		return false, nil
	}

	dotenvFileLines, _ := readDotenvFile(dotenvFile)
	variables := envbuilder.ParseVariablesOnly(dotenvFileLines)

	result := envbuilder.ValidateEnvironmentFileOnly(repositoryRoot, variables)

	return !result.HasErrors(), nil
}

var UpdateCmd = &cobra.Command{
	Use:           "update",
	Short:         "🔄 Automatically update DataRobot credentials",
	SilenceErrors: true,
	SilenceUsage:  true,
	Long: `Automatically update your '.env' file with fresh DataRobot credentials.

This command will:
  • Refresh your DataRobot API credentials
  • Update environment variables automatically
  • Preserve your existing custom settings

💡 Use this when your credentials expire or you need to refresh your connection.`,
	PreRunE: authenticateIfEnvIsValid,

	RunE: func(cmd *cobra.Command, _ []string) error {
		env, err := envflag.GetFlag(cmd)
		if err != nil {
			return err
		}

		dotenv, err := ensureInRepoWithDotenv(env, true)
		if err != nil {
			return cli.ErrSilent
		}

		_, _, err = updateDotenvFile(dotenv)
		if err != nil {
			log.Error(err)

			return cli.ErrSilent
		}

		return nil
	},
}

var ValidateCmd = &cobra.Command{
	Use:           "validate",
	Short:         "✅ Validate '.env' and environment variable configuration",
	SilenceErrors: true,
	SilenceUsage:  true,

	RunE: func(cmd *cobra.Command, _ []string) error {
		env, err := envflag.GetFlag(cmd)
		if err != nil {
			return err
		}

		dotenv, err := ensureInRepoWithDotenv(env, false)
		if err != nil {
			return cli.ErrSilent
		}

		repoRoot := filepath.Dir(dotenv)

		dotenvFileLines, _ := readDotenvFile(dotenv)

		// Parse variables from '.env' file
		parsedVars := envbuilder.ParseVariablesOnly(dotenvFileLines)

		// Validate using envbuilder
		result := envbuilder.ValidateEnvironment(repoRoot, parsedVars)

		// Display results with styling
		varStyle := lipgloss.NewStyle().Foreground(tui.DrPurple).Bold(true)
		valueStyle := lipgloss.NewStyle().Foreground(tui.DrGreen)

		// First, show all valid variables
		fmt.Println("\nValidating required variables:")

		for _, valResult := range result.Results {
			if valResult.Valid {
				fmt.Printf("  %s: %s\n",
					varStyle.Render(valResult.Field),
					valueStyle.Render(valResult.Value))
			}
		}

		// Then, show errors if any
		if result.HasErrors() {
			fmt.Println("\nValidation errors:")

			for _, valResult := range result.Results {
				if !valResult.Valid {
					fmt.Printf("\n%s: Required variable %s is not set\n",
						tui.ErrorStyle.Render("Error"), varStyle.Render(valResult.Field))

					if valResult.Help != "" {
						fmt.Printf("  Description: %s\n", valResult.Help)
					}

					fmt.Println("  Set this variable in your '.env' file or run `dr dotenv setup` to configure it.")
				}
			}

			return cli.ErrSilent
		}

		fmt.Println("\nValidation passed: all required variables are set.")

		return nil
	},
}
