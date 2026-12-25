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

package checkout

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/datarobot/cli/cmd/artifact/code/internal/dirprompt"
	"github.com/datarobot/cli/cmd/artifact/code/internal/format"
	"github.com/datarobot/cli/internal/auth"
	"github.com/datarobot/cli/internal/cli"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/drapi/filesapi"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/datarobot/cli/internal/telemetry"
	"github.com/datarobot/cli/internal/workload"
	"github.com/datarobot/cli/internal/workload/envflag"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/spf13/cobra"
)

type Deps struct {
	GetArtifact   func(string) (*workload.Artifact, error)
	Files         filesapi.Client
	PromptDir     dirprompt.PromptFunc
	PromptVersion dirprompt.PromptNoDefaultFunc
}

func defaultDeps() Deps {
	return Deps{
		GetArtifact:   workload.GetArtifact,
		Files:         filesapi.New(),
		PromptDir:     dirprompt.AskWithDefault,
		PromptVersion: dirprompt.Ask,
	}
}

func init() {
	// Per project rules: bind only the env var, read the flag directly from cobra.
	_ = viperx.BindEnv(cli.YesFlagName, "DATAROBOT_CLI_NON_INTERACTIVE")
}

func Cmd() *cobra.Command {
	return cmdWithDeps(defaultDeps())
}

func cmdWithDeps(deps Deps) *cobra.Command {
	var outputFormat outputformat.OutputFormat

	c := &cobra.Command{
		Use:          "checkout [<ver>]",
		Short:        "Download a version snapshot for read-only inspection.",
		SilenceUsage: true,
		Args:         cobra.MaximumNArgs(1),
		Long: `Download a specific catalog version into
'.datarobot/workload/.checkouts/<version-id>/' for read-only inspection. Your
working directory is never touched, and neither is the record of what the
project is linked to or last synced. The snapshot and a history entry are
written under the state directory.

The version argument may be a full version ID or any unique prefix.
If omitted (and --yes is not set), you will be prompted.

With --clean, remove existing checkout directories instead of downloading:
no positional argument removes all checkouts; a positional argument
removes only the matching one.

Run 'dr artifact code init <artifact-id>' first to link a project
directory to an artifact.

Example:
  dr artifact code checkout
  dr artifact code checkout abcdef12
  dr artifact code checkout abcdef12 --dir ./service
  dr artifact code checkout --clean
  dr artifact code checkout abcdef12 --clean`,
		PreRunE: auth.EnsureAuthenticatedE,
		RunE: func(cmd *cobra.Command, args []string) error {
			outputFormat = outputformat.GetFormat(cmd)

			return runCheckout(cmd, args, outputFormat, deps)
		},
	}

	outputformat.AddFlag(c, &outputFormat)

	c.Flags().String("dir", "", "Project directory (default: current directory).")
	envflag.Add(c)
	c.Flags().Bool("clean", false, "Remove checkout directories instead of downloading.")
	c.Flags().BoolP(cli.YesFlagName, "y", false, "Skip interactive prompts.")

	// The version argument is deliberately not reported: it may be any unique
	// prefix, so what it identifies is a catalog version of one project rather
	// than anything comparable across runs. Whether one was given at all is
	// the part that says how the command was used.
	telemetry.TrackWith(c, func(cmd *cobra.Command, args []string) map[string]any {
		clean, _ := cmd.Flags().GetBool("clean")

		return map[string]any{
			"clean":         clean,
			"version_given": len(args) > 0,
			"yes":           cli.IsNonInteractive(cmd),
			"output_format": string(outputFormat),
		}
	})

	return c
}

func runCheckout(cmd *cobra.Command, args []string, outputFormat outputformat.OutputFormat, deps Deps) error {
	yes := cli.IsNonInteractive(cmd)

	dirFlag, _ := cmd.Flags().GetString("dir")
	clean, _ := cmd.Flags().GetBool("clean")

	dir, err := resolveProjectDir(dirFlag, yes, deps.PromptDir)
	if err != nil {
		return err
	}

	env, err := envflag.Get(cmd)
	if err != nil {
		return err
	}

	t := wapi.Target{Dir: dir, Env: env}

	if env == "" {
		format.StateNotice(cmd.ErrOrStderr(), wapi.EnsureMigrated(dir))
	}

	if !t.Exists() {
		return fmt.Errorf("not linked to an artifact. Run 'dr artifact code init <id>%s' first", manifest.DirFlag(dir)+manifest.EnvFlag(env))
	}

	if clean {
		var arg string

		if len(args) == 1 {
			arg = args[0]
		}

		return runClean(cmd.OutOrStdout(), outputFormat, t, arg)
	}

	// Before the version question: a project with nothing synced has no
	// version to name, and asking for one would only fail after the answer.
	cfg, err := syncedCatalog(t)
	if err != nil {
		return err
	}

	verArg, err := resolveVersionArg(cmd.ErrOrStderr(), dir, args, yes, deps.PromptVersion)
	if err != nil {
		return err
	}

	return runDownload(cmd.OutOrStdout(), outputFormat, t, cfg, verArg, deps)
}

func resolveProjectDir(dirFlag string, yes bool, prompt dirprompt.PromptFunc) (string, error) {
	dir, err := dirprompt.ResolveDir(dirFlag, yes, prompt)
	if err != nil {
		return "", err
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve dir %s: %w", dir, err)
	}

	return abs, nil
}

func resolveVersionArg(stderr io.Writer, dir string, args []string, yes bool, prompt dirprompt.PromptNoDefaultFunc) (string, error) {
	if len(args) == 1 {
		return args[0], nil
	}

	if yes {
		return "", errors.New("a version argument is required (or pass --clean to remove checkouts)")
	}

	// Prose rather than a Next: block, because this is help with the question
	// below and the command is not done. The --dir goes along: the directory
	// may have been passed or prompted for, and a bare command run from here
	// would list some other project.
	fmt.Fprintf(stderr, "Run 'dr artifact code versions%s' to list available versions.\n", manifest.DirFlag(dir))

	return prompt("Code version ID")
}
