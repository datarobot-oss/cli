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

package initcmd

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/datarobot/cli/cmd/artifact/code/internal/dirprompt"
	"github.com/datarobot/cli/cmd/artifact/code/internal/format"
	"github.com/datarobot/cli/internal/auth"
	"github.com/datarobot/cli/internal/cli"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/drapi"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/datarobot/cli/internal/telemetry"
	"github.com/datarobot/cli/internal/workload"
	wldoctor "github.com/datarobot/cli/internal/workload/doctor"
	"github.com/datarobot/cli/internal/workload/envflag"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/spf13/cobra"
)

// Test seam: cmd_test.go reassigns this to stub the HTTP call.
var getArtifactFn = workload.GetArtifact

func Cmd() *cobra.Command {
	var outputFormat outputformat.OutputFormat

	c := &cobra.Command{
		Use:          "init [<artifact-id>]",
		Short:        "Link a project directory to an existing artifact.",
		SilenceUsage: true,
		Long: `Link a local project directory to an existing DataRobot
artifact in your deployment infrastructure.

This command creates a '.datarobot/workload/' state directory at the project
root and records which artifact, catalog, and version the directory is
bound to. Subsequent 'sync' invocations use this state to push local edits
and pull remote changes.

The artifact must already exist before running 'init'. Create it via
'dr artifact create' or in the DataRobot UI.

With --with-manifest, init also writes a .datarobot.yaml from the workload that
runs the artifact, for deploying the code to another install. The file binds no
workload, and its credential references name PLACEHOLDER. Pass --workload-id to
choose the workload when none or several run the artifact.

By default, output is human-readable. Use --output-format json for
machine-parseable output.

Example:
  dr artifact code init art-abc-123                  # interactive: prompt for dir
  dr artifact code init art-abc-123 --yes            # non-interactive: cwd
  dr artifact code init art-abc-123 --dir ./service  # link ./service
  dr artifact code init art-abc-123 --yes --output-format json
  dr artifact code init art-abc-123 --with-manifest
  dr artifact code init art-abc-123 --with-manifest --workload-id 68b0c1d2e3f4a5b6c7d8e9f0`,
		Args:    cobra.MaximumNArgs(1),
		PreRunE: auth.EnsureAuthenticatedE,
		RunE: func(cmd *cobra.Command, args []string) error {
			outputFormat = outputformat.GetFormat(cmd)

			return runInit(cmd, args, outputFormat)
		},
	}

	outputformat.AddFlag(c, &outputFormat)

	c.Flags().String("dir", "", "Project directory (default: current directory).")
	envflag.Add(c)
	c.Flags().BoolP(cli.YesFlagName, "y", false, "Skip interactive prompts; use defaults.")
	c.Flags().Bool(withManifestFlag, false,
		"Also write .datarobot.yaml from the workload that runs the artifact, to deploy the code to another install.")
	c.Flags().String(workloadIDFlag, "", "With --with-manifest, use this workload instead of looking one up.")

	// Bind only the env var (DATAROBOT_CLI_NON_INTERACTIVE) to viper. The --yes
	// flag itself is read directly from cmd.Flags() in runInit so an explicit
	// --yes does not leak into viper.AllSettings() and persist to drconfig.yaml.
	_ = viperx.BindEnv(cli.YesFlagName, "DATAROBOT_CLI_NON_INTERACTIVE")

	telemetry.TrackWith(c, func(cmd *cobra.Command, args []string) map[string]any {
		yes := cli.IsNonInteractive(cmd)

		return map[string]any{
			"artifact_id":   telemetry.FirstArg(args),
			"yes":           yes,
			"with_manifest": cmd.Flags().Changed(withManifestFlag),
			"output_format": string(outputFormat),
		}
	})

	return c
}

func runInit(cmd *cobra.Command, args []string, outputFormat outputformat.OutputFormat) error {
	yes := cli.IsNonInteractive(cmd)
	dirFlag, _ := cmd.Flags().GetString("dir")

	dir, err := dirprompt.ResolveDir(dirFlag, yes, dirprompt.AskWithDefault)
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

	if t.Exists() {
		return alreadyLinked(cmd, t, givenArtifactID(args), outputFormat)
	}

	artifactID, err := dirprompt.ResolveArtifactID(args, yes, dirprompt.Ask)
	if err != nil {
		return err
	}

	art, err := fetchArtifact(artifactID)
	if err != nil {
		return err
	}

	// Before the link, so a failure here leaves nothing behind.
	portable, err := getManifest(cmd, art, t.Env)
	if err != nil {
		return err
	}

	codeRef := workload.ExtractCodeRef(*art)
	opts := buildInitOptions(artifactID, codeRef)

	if err := wapi.Initialize(t, opts); err != nil {
		if errors.Is(err, wapi.ErrAlreadyLinked) {
			return alreadyLinked(cmd, t, artifactID, outputFormat)
		}

		return err
	}

	return finishInit(cmd, t, *art, portable, outputFormat)
}

func finishInit(
	cmd *cobra.Command, t wapi.Target, art workload.Artifact, portable *portableManifest,
	outputFormat outputformat.OutputFormat,
) error {
	result := newInitResult(art, t.Dir)
	result.env = t.Env

	if withManifest, _ := cmd.Flags().GetBool(withManifestFlag); withManifest && portable == nil {
		result.ManifestStatus = manifestNone
	}

	if portable != nil {
		if err := portable.write(cmd.ErrOrStderr(), t, &result); err != nil {
			result.ManifestStatus = manifestFailed

			// The link exists; keep stdout informative for JSON consumers.
			if outputFormat == outputformat.OutputFormatJSON {
				_ = renderInitResult(cmd.ErrOrStderr(), outputFormat, result)
			}

			return err
		}

		fmt.Fprintf(cmd.ErrOrStderr(),
			"To deploy this to another install, delete %s first: it names this install's artifact.\n",
			t.StateDir())
	}

	return renderInitResult(cmd.ErrOrStderr(), outputFormat, result)
}

func fetchArtifact(artifactID string) (*workload.Artifact, error) {
	art, err := getArtifactFn(artifactID)
	if err != nil {
		var httpErr *drapi.HTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("artifact %s not found", artifactID)
		}

		return nil, err
	}

	return art, nil
}

// givenArtifactID is the positional id, if init was called with one, so a
// remedy can name it before anything resolves it.
func givenArtifactID(args []string) string {
	if len(args) == 0 {
		return ""
	}

	return args[0]
}

// LastSyncedVersionID stays empty so the first sync detects drift and runs
// a full three-way diff against the remote manifest.
func buildInitOptions(artifactID string, codeRef *workload.DatarobotCodeRef) wapi.InitOptions {
	opts := wapi.InitOptions{ArtifactID: artifactID}

	if codeRef != nil {
		opts.CatalogID = codeRef.CatalogID
	}

	return opts
}

// reportAlreadyLinked handles the already-linked branch: the project is
// already linked and the user tried to init again. It fetches the linked
// artifact to determine health and branches:
//   - Corrupt config (unreadable linked state): report unreadable, remedy
//     names doctor --relink with the id init was given, never deletion.
//   - Gone (404) or catalog mismatch: interactive → offer to relink in place;
//     non-interactive → print guidance naming doctor --relink.
//   - Healthy (or non-404 error — can't determine): keep abort behavior,
//     point to doctor for diagnosis. No delete advice anywhere.
//
// JSON mode: the abort emits a single JSON object on stdout
// {status:error, error:already-linked, artifactId:<id|null>, remedy:<guidance>}
// with human text on stderr, exit 1.
func reportAlreadyLinked(cmd *cobra.Command, dir, givenID string, outputFormat outputformat.OutputFormat) error {
	stderr := cmd.ErrOrStderr()

	cfg, err := wapi.Target{Dir: dir}.LoadConfig()
	if err != nil {
		// Corrupt config: cannot read the linked artifact id. Do NOT fetch;
		// report unreadable, remedy names doctor --relink, never deletion.
		// The underlying LoadConfig error is wrapped so the user sees the
		// root cause (e.g. JSON parse error), and the config path is included
		// in both text and JSON stderr so the user knows which file is bad.
		configPath := wapi.Target{Dir: dir}.ConfigPath()

		wrappedErr := fmt.Errorf("init aborted: project already linked (config unreadable at %s): %w", configPath, err)

		if outputFormat == outputformat.OutputFormatJSON {
			renderAlreadyLinkedJSON(cmd.OutOrStdout(), nil, relinkRemedy(dir, givenID))

			fmt.Fprintf(stderr, "Project is already linked but the config at %s is unreadable: %v\n", configPath, err)
			fmt.Fprintln(stderr, corruptConfigRemedy(dir, givenID))

			cmd.SilenceErrors = true

			return cli.ErrSilent
		}

		printCorruptConfig(cmd.OutOrStdout(), dir, givenID)

		return wrappedErr
	}

	// Fetch the linked artifact to determine health.
	art, fetchErr := getArtifactFn(cfg.ArtifactID)

	gone := wldoctor.IsNotFound(fetchErr)

	mismatch := false
	if fetchErr == nil && art != nil {
		mismatch = wldoctor.IsCatalogMismatch(cfg.CatalogID, art)
	}

	if gone || mismatch {
		return handleGoneOrMismatch(cmd, dir, cfg, givenID, outputFormat, gone)
	}

	// Healthy (or non-404 error — can't determine, treat as healthy).
	const remedy = "dr artifact code doctor"

	if outputFormat == outputformat.OutputFormatJSON {
		artifactID := cfg.ArtifactID

		renderAlreadyLinkedJSON(cmd.OutOrStdout(), &artifactID, remedy)

		printAlreadyLinkedHealthy(stderr, cfg.ArtifactID, dir)

		cmd.SilenceErrors = true

		return cli.ErrSilent
	}

	printAlreadyLinkedHealthy(cmd.OutOrStdout(), cfg.ArtifactID, dir)

	return errors.New("init aborted: project already linked")
}

// alreadyLinked reports a project that is already linked. The relink offer and
// the doctor remedies it carries work on the default environment only, so a
// named environment gets the plain fact and where its state is.
func alreadyLinked(cmd *cobra.Command, t wapi.Target, givenID string, outputFormat outputformat.OutputFormat) error {
	if t.Env == "" {
		return reportAlreadyLinked(cmd, t.Dir, givenID, outputFormat)
	}

	return fmt.Errorf("environment %q is already linked; its state is in %s", t.Env, t.StateDir())
}
