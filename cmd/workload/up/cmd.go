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

// Package up implements `dr workload up`: read the committed manifest, work
// out what differs from what is running, and apply only that. The command is
// the shell; the deploy lives in internal/workload/up.
package up

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/datarobot/cli/cmd/internal/pollflags"
	"github.com/datarobot/cli/cmd/workload/internal/envconfirm"
	"github.com/datarobot/cli/cmd/workload/internal/idargs"
	"github.com/datarobot/cli/internal/auth"
	"github.com/datarobot/cli/internal/cli"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/drapi"
	"github.com/datarobot/cli/internal/features"
	"github.com/datarobot/cli/internal/misc/reader"
	"github.com/datarobot/cli/internal/outputformat"
	platformdoctor "github.com/datarobot/cli/internal/platform/doctor"
	"github.com/datarobot/cli/internal/telemetry"
	"github.com/datarobot/cli/internal/usecase"
	"github.com/datarobot/cli/internal/workload"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/sync"
	"github.com/datarobot/cli/internal/workload/up"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/datarobot/cli/tui"
	"github.com/spf13/cobra"
)

// Per-phase wait defaults. A deploy is slower than the shared defaults
// assume: an image build routinely runs for minutes.
const (
	defaultPollInterval = 5 * time.Second
	defaultPollTimeout  = 30 * time.Minute
)

// runFn is the deploy, swapped by this package's tests so the shell's own
// behaviour (flag refusal, stream separation, envelope shape) can be checked
// without a network.
var runFn = up.Run

// isStdinTerminalFn answers whether a person is there to be asked. A test
// harness always pipes stdin, so the tests that are about what happens on a
// terminal replace it.
var isStdinTerminalFn = reader.IsStdinTerminal

// canAskFn is whether a y/N question has a terminal on both of its ends,
// swapped by tests that have neither.
var canAskFn = idargs.CanAsk

// upResult is the stable JSON shape emitted by --output-format json. BuildID
// is a pointer so it is null rather than empty when no build happened, which
// is the difference between "skipped" and "produced nothing".
type upResult struct {
	// Environment is the named environment the run acted in, null for the default.
	Environment *string     `json:"environment"`
	WorkloadID  string      `json:"workloadId"`
	Name        string      `json:"name"`
	Status      string      `json:"status"`
	Endpoint    string      `json:"endpoint"`
	ArtifactID  string      `json:"artifactId"`
	BuildID     *string     `json:"buildId"`
	Action      string      `json:"action"`
	Locked      bool        `json:"locked"`
	Plan        up.PlanJSON `json:"plan"`

	// UseCaseID is the Use Case this run was asked to link the workload to,
	// null when none was. It is what was asked, as plan.useCase is; whether
	// the link was made is in action and the error.
	UseCaseID *string `json:"useCaseId"`
	// UseCaseLinked is true when this run added the link to a workload that
	// already existed, including a run that then failed to build or roll.
	UseCaseLinked bool `json:"useCaseLinked"`
	// Env is what --sync-env did before the plan was
	// computed. A rotation edits no file and shows in no plan, so without
	// these a run that re-sent a secret is indistinguishable from one that
	// did nothing at all.
	Env envJSON `json:"env"`
}

// envJSON is the .env re-entry's side of a deploy.
type envJSON struct {
	KeysAdded     int `json:"keysAdded"`
	ValuesUpdated int `json:"valuesUpdated"`
	// NamesRemoved is how many entries the reconciliation took out because
	// .env no longer names them. Reported apart from the rest because it is
	// the one act that loses configuration: a pipeline reading this has to be
	// able to tell a run that added three variables from one that added three
	// and dropped four.
	NamesRemoved   int `json:"namesRemoved"`
	SecretsRotated int `json:"secretsRotated"`
	SecretsFailed  int `json:"secretsNotRotated"`
	SecretsPending int `json:"secretsPending"`
	// Literals names the variables this run wrote into the manifest in the
	// clear, so an audit step can check them without parsing the YAML. The
	// same list `dr workload config` reports under envLiterals, because it is
	// the same edit to the same committed file.
	Literals []string `json:"literals"`
}

// warnSecretStillServing covers the one thing --sync-env can do that a
// deploy cannot finish: re-send a secret.
//
// The credential store takes the new value immediately, but a container reads
// its credentials when it starts, so the workload keeps serving the old one
// until it is replaced. A deploy that had something else to do replaces it on
// the way past; a deploy that found nothing else leaves the rotation sitting
// in the store, under a summary that says the workload is up to date. It is,
// about the manifest, which is why this says the other half out loud.
func warnSecretStillServing(stderr io.Writer, result up.Result, f flags) {
	if f.dryRun || result.Env.SecretsRotated == 0 || !up.ReplacesNothing(result.Action) {
		return
	}

	dir := manifest.DirFlag(f.dir) + manifest.EnvFlag(f.env)

	fmt.Fprintf(stderr,
		"\n  %s %d re-sent %s reached the credential store, and this deploy replaced no container, "+
			"so the workload still serves the value it started with.\n    Restart it to pick %s up:\n"+
			"      dr workload stop --yes%s\n      dr workload start --yes%s\n",
		tui.WarnStyle.Render("!"), result.Env.SecretsRotated,
		plural(result.Env.SecretsRotated, "secret", "secrets"),
		plural(result.Env.SecretsRotated, "it", "them"), dir, dir)
}

// plural picks the word for count, the way the wizard's own reporting does.
func plural(count int, one, many string) string {
	if count == 1 {
		return one
	}

	return many
}

// envLiterals keeps the envelope's list a list. A run with no .env flags has
// nothing to name, and an absent key encoded as null would make every consumer
// guard for it before iterating.
func envLiterals(names []string) []string {
	if names == nil {
		return []string{}
	}

	return names
}

// useCaseID is the envelope's Use Case, null when the run asked for none. It
// comes from the result rather than the plan, so a run that failed before its
// plan still names the id it was asked for.
func useCaseID(id string) *string {
	if id == "" {
		return nil
	}

	return &id
}

// buildID is the envelope's build reference: the id when a build ran, null
// when none did. An empty string would read as a build that produced nothing.
func buildID(id string) *string {
	if id == "" {
		return nil
	}

	return &id
}

type flags struct {
	dir      string
	yes      bool
	dryRun   bool
	diff     bool
	confirm  bool
	detach   bool
	promote  bool
	force    bool
	syncEnv  bool
	specFile string
	env      string

	useCaseID string

	// bindingFlags exist only to be refused. Cobra's own "unknown flag"
	// message would leave the user guessing where binding lives, and these
	// two are the obvious things to reach for.
	workloadID string
	name       string
}

func Cmd() *cobra.Command {
	var (
		outputFormat outputformat.OutputFormat
		f            flags
		poll         pollflags.Set
		facts        runFacts
	)

	cmd := &cobra.Command{
		Use:   "up",
		Short: "Declare the workload's config in .datarobot.yaml and deploy it.",
		Long: `Read the committed .datarobot.yaml, compare it and the working tree against
what is running, and apply the difference.

The plan is printed, then carried out. Nothing to do is "Already up to date"
and exit 0. Use --dry-run to see the plan and stop, which is also the answer
to "what would this deploy" in CI.

Only fields the manifest mentions are managed. A setting the file never names
survives every deploy, and deleting a line stops managing that field rather
than reverting it. Change something in the UI that the file does name and the
next run puts it back, and says so.

With no manifest, this runs the same setup 'dr workload config' runs, writes
.datarobot.yaml, says so, and deploys. Commit that file: later deploys read
it to find the workload. A project with no Dockerfile is refused, naming the
flags that settle it. --dry-run shows the file and the plan without writing.

Non-interactive:

  dr workload up --yes                      deploy, asking nothing
  dr workload up --yes --dry-run            show the file and the plan first

--yes answers every prompt, including the confirmation for rolling a locked
version. DATAROBOT_CLI_NON_INTERACTIVE=true does the same in a pipeline.
Without a terminal nothing is asked either; --output-format json skips the
setup wizard only.

A manifest that names a published image deploys in one call. One that asks the
platform to build creates an artifact, pushes the working tree to it and waits
for an image first, so the first deploy of such a project takes as long as the
build does. A build the deploy believes would produce the image already on the
artifact is skipped; --force-build says otherwise.

An environment variable, a port, a probe or a route is read when the container
starts, so a deploy that changes only those keeps the image the running one has
and takes seconds rather than minutes. Anything else builds: the code, the
Dockerfile, the execution environment, a container or group added, a change of
workload kind, a current version that was never built, and --force-build.

Deploying onto a workload that already exists rolls it: the file's version is
swapped in, the endpoint does not change, and the generation already serving
keeps serving until the new one is ready. A change the image can take, on a
draft, is written to that artifact and the workload rolled onto it again, so
no new version is made; anything else is a new version. When the version
serving is locked, an interactive run asks for the workload name to be typed
back. A run with no terminal, or --yes, rolls without asking. Locking is
one-way, so the next version of a locked artifact is a new artifact rather
than a change to it, and it is locked to match. That is why a locked workload
keeps deploying without --promote being passed again.

A change that moves only the sizing, such as a replica count or a resource
allocation, is applied in place instead. Nothing is built and no version is
made, because what the workload runs has not changed. A deploy that moves both
sends the sizing with the rollout, so the new version comes up with it.

Two flags are for looking before leaping. --diff prints the plan as a unified
diff, with context around each change and nothing truncated, instead of the
changed-fields summary. --confirm asks '? Apply this deploy? (y/N)' on stderr
after the plan is printed and deploys only on yes; when the run is
non-interactive it is suppressed and behaves as if it was not given. To look
without touching, --dry-run --diff is the combination.

When the install does not have the file's workloadId, an interactive run asks
what to do: copy the file to a new environment and leave this one as it is,
deploy a new workload and write its ID into this file, or cancel. A copy with
credential references stops there and names the commands that finish it. A
non-interactive run, or --dry-run, asks nothing and plans a new workload.

A workload that is not ready to be deployed onto is dealt with rather than
refused. One still starting or stopping is waited out and then re-read, so the
plan is built against where it landed, and so is one already being rolled onto
a new version, which reports itself running for the whole of the swap. A
stopped one is started and then reconciled in the same run, which is one
command whether the file asks for a start alone or for a start and a new
version.

An errored workload is rolled onto like any other when the deploy gives it
something new to run: a code change, a change to the file, or --force-build,
which is the fix when the registry no longer has the image. The plan names the
platform's reason for the failure. With nothing new to deploy the run is refused,
unless the one change is a Use Case link, which touches nothing it runs.

--use-case-id <id> links the workload to a Use Case, as useCaseId at the top
of .datarobot.yaml does; when both are set they have to agree. A first deploy
sends it with the create. On a workload that exists the link is checked and,
if it is missing, added; links to other Use Cases are left as they are. A link
alone builds and rolls nothing, and a workload already linked is up to date.
A Use Case with Enclaves needs runtime.enclaveSelectionPolicy in the file, or
the run is refused with ENCLAVE_TARGETING_REQUIRED, as a create is. When the
links or the Use Case cannot be read, or the link is refused, the run stops
before changing anything; --dry-run warns and previews the link instead.

Examples:
  dr workload up
  dr workload up --dry-run
  dr workload up --yes --output-format json
  dr workload up --use-case-id 68b0aa11bb22cc33dd44ee55`,
		Args:         cobra.NoArgs,
		PreRunE:      auth.EnsureAuthenticatedE,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			outputFormat = outputformat.GetFormat(cmd)

			return run(cmd, f, poll, outputFormat, &facts)
		},
	}

	outputformat.AddFlag(cmd, &outputFormat)
	addFlags(cmd, &f, &poll)

	_ = viperx.BindEnv(cli.YesFlagName, "DATAROBOT_CLI_NON_INTERACTIVE")

	telemetry.TrackWith(cmd, func(cmd *cobra.Command, _ []string) map[string]any {
		nonInteractive := cli.IsNonInteractive(cmd)

		props := map[string]any{
			"yes":         nonInteractive,
			"dry_run":     f.dryRun,
			"diff":        f.diff,
			"confirm":     f.confirm,
			"detach":      f.detach,
			"promote":     f.promote,
			"force_build": f.force,
			// Whether it was given, never the id.
			"use_case_id_provided": cmd.Flags().Changed("use-case-id"),
			// Whether a Use Case was asked for at all, by the flag or by
			// useCaseId in the file, never the id.
			"use_case_requested": facts.useCaseRequested,
			"output_format":      string(outputFormat),
		}

		maps.Copy(props, facts.synced.Properties())

		return props
	})

	return cmd
}

func addFlags(cmd *cobra.Command, f *flags, poll *pollflags.Set) {
	cmd.Flags().StringVar(&f.dir, "dir", "", "Project directory; the manifest is searched upward from here.")
	idargs.AddEnvFlag(cmd)
	cmd.Flags().BoolVarP(&f.yes, cli.YesFlagName, "y", false, `Assume "yes" as answer to all prompts.`)
	cmd.Flags().BoolVar(&f.dryRun, "dry-run", false, "Print the plan and change nothing.")
	// The help says what changes about the rendering rather than leaving the
	// reader to run it to find out: the default plan is the summary, the
	// diff is the detail, and neither says anything the other does not.
	cmd.Flags().BoolVar(&f.diff, "diff", false,
		"Render the plan as a unified diff instead of the changed-fields list: "+
			"every field the file names appears, unchanged ones as context that collapses when it runs long, "+
			"and nothing is truncated. Combine with --dry-run to look without touching.")
	// The suppression is documented in the flag itself because it is the one
	// surprise the flag carries: someone piping output and passing --confirm
	// would otherwise wait on a prompt that never comes, with no word of why.
	cmd.Flags().BoolVar(&f.confirm, "confirm", false,
		"Ask '? Apply this deploy? (y/N)' on stderr after printing the plan, and deploy only on yes; "+
			"anything else, including an empty answer, declines and deploys nothing. "+
			"Suppressed when the run is non-interactive: --yes, --output-format json, "+
			"DATAROBOT_CLI_NON_INTERACTIVE, or a stdin or stderr that is not a terminal. "+
			"When suppressed it behaves as if the flag was not given.")
	cmd.Flags().BoolVar(&f.detach, "detach", false, "Return once the deploy is requested; do not wait for it to serve.")
	cmd.Flags().BoolVar(&f.promote, "promote", false,
		"Make the version that ends up live permanent by locking its artifact, even when this deploy "+
			"minted no new version. Locking is one-way.")
	cmd.Flags().BoolVar(&f.force, "force-build", false,
		"Rebuild the image even when the working tree matches what was last synced, and roll the "+
			"result out. This is how to recover a workload whose image is gone from the registry.")

	// The same two flags `dr workload config` takes, because the first run of
	// this command already reads .env: with no manifest it is the wizard. A
	// deploy stays a function of the committed repo, since neither flag does
	// anything unless it is passed.
	cmd.Flags().BoolVar(&f.syncEnv, "sync-env", false,
		"Before deploying, bring the manifest into line with .env: add the variables it does not declare, "+
			"rewrite a literal whose value has moved, and re-send the credential behind a secret. Prints what "+
			"it would do and asks first, removals included: a name .env no longer carries is taken out. A "+
			"re-sent secret reaches the containers this deploy replaces; a deploy with nothing else to do "+
			"replaces none, and says how to restart.")

	cmd.Flags().StringVar(&f.specFile, "spec-file", "",
		"On a first deploy, take the setup's answers from a prepared artifact or workload spec (JSON or YAML) "+
			"instead of the wizard; .datarobot.yaml is written from it. Refused once a manifest exists. An artifact "+
			"spec names no workload, so without a terminal set it up with 'dr workload config --spec-file ... --name ...' first.")

	cmd.Flags().StringVar(&f.useCaseID, "use-case-id", "",
		"Link the workload to this Use Case: in the create on a first deploy, by adding the link on a workload "+
			"that exists. Other links are kept. Must agree with useCaseId in .datarobot.yaml when that is set.")

	cmd.Flags().StringVar(&f.workloadID, "workload-id", "", "")
	cmd.Flags().StringVar(&f.name, "name", "", "")
	_ = cmd.Flags().MarkHidden("workload-id")
	_ = cmd.Flags().MarkHidden("name")

	// Deliberately not pollflags.Register: it would add a --wait that
	// contradicts --detach.
	cmd.Flags().Var(pollflags.PositiveDuration(&poll.Interval, defaultPollInterval),
		"poll-interval", "How often to check on a deploy in progress.")
	cmd.Flags().Var(pollflags.PositiveDuration(&poll.Timeout, defaultPollTimeout),
		"poll-timeout", "How long each wait the deploy does, including the build and the rollout, may take "+
			"before giving up. Giving up ends the wait, not the deploy.")
}

// runFacts is what a run leaves behind for the telemetry event.
type runFacts struct {
	// synced is the size of the code sync the run ran.
	synced sync.Size

	// useCaseRequested reports that the run was asked to link a Use Case.
	useCaseRequested bool
}

// resolveTarget is where the run looks and which environment it acts in.
func resolveTarget(cmd *cobra.Command, f flags) (string, string, error) {
	dir, err := resolveDir(f.dir)
	if err != nil {
		return "", "", err
	}

	env, err := idargs.EnvFlag(cmd)

	return dir, env, err
}

// run deploys and leaves what the telemetry event needs in facts.
func run(cmd *cobra.Command, f flags, poll pollflags.Set, format outputformat.OutputFormat, facts *runFacts) error {
	*facts = runFacts{}

	if err := checkFlags(cmd, f); err != nil {
		return err
	}

	dir, env, err := resolveTarget(cmd, f)
	if err != nil {
		return err
	}

	f.env = env

	json := format == outputformat.OutputFormatJSON

	yes := cli.IsNonInteractive(cmd)

	// JSON output implies non-interactive: a wizard drawn on stderr while
	// stdout is being parsed is a trap for whoever is parsing it.
	nonInteractive := yes || json || !isStdinTerminalFn()

	// One reader over stdin for the whole run, because a deploy can ask twice:
	// the .env question below, and then the typed confirmation a locked
	// production roll needs. A reader per prompt loses whatever the previous
	// one buffered past the line it returned, which is the answer to the
	// second question when both were typed ahead or pasted together.
	stdin := bufio.NewReader(cmd.InOrStdin())

	// Under the command's own context: the one main.go derives from SIGINT.
	// Without it a deploy could not be stopped: signal.NotifyContext takes
	// away the process's default death on a signal, and nothing below read
	// the context it put in its place, so Ctrl-C on a piped or CI run did
	// nothing at all.
	result, runErr := runFn(cmd.Context(), up.Options{
		Target:         wapi.Target{Dir: dir, Env: env},
		ChooseMissing:  askMissing(cmd, nonInteractive, stdin),
		NonInteractive: nonInteractive,
		DryRun:         f.dryRun,
		Diff:           f.diff,
		Detach:         f.detach,
		Lock:           f.promote,
		Confirm:        rollConfirm(cmd, yes, stdin),
		ConfirmApply:   applyConfirm(cmd, f.confirm, nonInteractive || !canAskFn(cmd), stdin),
		ForceBuild:     f.force,
		SyncEnv:        f.syncEnv,
		SpecFile:       f.specFile,
		UseCaseID:      f.useCaseID,
		// The flag alone, not cli.IsNonInteractive: the environment variable
		// that suppresses wizards in CI is not consent to overwrite a value on
		// the tenant, which is the line `dr workload delete` already draws.
		ConfirmEnv: envconfirm.Ask(cmd.ErrOrStderr(), stdin, envconfirm.Policy{
			Yes:    f.yes,
			DryRun: f.dryRun,
			// Both ends, through the same check the id prompts use: the
			// question goes to stderr, and a prompt written to a redirected
			// stderr is one nobody can see and the run blocks on.
			Interactive: !json && idargs.CanAsk(cmd),
			// No Silent, even under JSON. This command keeps a real stderr
			// whatever the output format, because the plan it prints is for a
			// person and only stdout has to stay parseable, so the table is
			// shown here and the refusal can point at it. `config` is the
			// other way round: it hands the wizard no writer at all under
			// JSON, so there the table really is absent.
		}),
		ConfirmDelete: envconfirm.AskDelete(cmd.ErrOrStderr(), stdin, envconfirm.Policy{
			Yes:         f.yes,
			DryRun:      f.dryRun,
			Interactive: !json && idargs.CanAsk(cmd),
		}),
		ConfirmReuse: envconfirm.AskReuse(cmd.ErrOrStderr(), stdin, envconfirm.Policy{
			Yes:         f.yes,
			DryRun:      f.dryRun,
			Interactive: !json && idargs.CanAsk(cmd),
		}),
		PollInterval: poll.Interval,
		PollTimeout:  poll.Timeout,
		Stderr:       cmd.ErrOrStderr(),
		Spinner:      !json && !nonInteractive,
	})

	*facts = runFacts{synced: result.Sync, useCaseRequested: result.UseCaseID != ""}

	// Every command suggested from here on has to name the environment the run
	// ended in, which the missing-workload question can change.
	f.env = cmp.Or(result.Environment, f.env)

	return pointToDoctor(report(cmd, f, format, result, runErr), result)
}

// doctorStatuses are the answers `dr doctor` explains: rejected credentials, a
// missing seat or feature flag, a release without the Workload API, and a
// proxy that is switched off.
var doctorStatuses = map[int]bool{
	http.StatusUnauthorized: true,
	http.StatusForbidden:    true,
	http.StatusNotFound:     true,
	http.StatusBadGateway:   true,
}

// workloadRoutePath marks a request to the Workload API, the route `dr doctor`
// probes.
const workloadRoutePath = "/api/v2/workloads/"

// pointToDoctor adds a line that names `dr doctor` to a refusal from the
// platform, when the command is switched on. A run that already created a
// workload or a build was accepted by the platform, so it gets no line, and
// neither does any other error. The original *drapi.HTTPError stays reachable
// through errors.As.
func pointToDoctor(err error, result up.Result) error {
	var httpErr *drapi.HTTPError

	if reportable(result) || !features.Enabled(platformdoctor.Gate) ||
		!errors.As(err, &httpErr) || !doctorExplains(httpErr) {
		return err
	}

	return fmt.Errorf("%w\nTo find out whether this install lets you deploy a Workload, run `dr doctor`.", err)
}

// doctorExplains reports whether `dr doctor` can account for a refusal. A 401
// or 502 says something about the install whatever the route. A 403 or 404
// does only on a Workload API route: on any other, such as the read of the
// artifact the manifest names, a 404 usually means the id belongs to another
// install.
func doctorExplains(httpErr *drapi.HTTPError) bool {
	if !doctorStatuses[httpErr.StatusCode] {
		return false
	}

	if httpErr.StatusCode != http.StatusForbidden && httpErr.StatusCode != http.StatusNotFound {
		return true
	}

	requested, err := url.Parse(httpErr.URL)

	return err == nil && strings.Contains(requested.Path+"/", workloadRoutePath)
}

// report is what the run says once the deploy has returned: nothing after a
// decline, the interrupt explained, and the result rendered when there is one
// worth showing.
func report(cmd *cobra.Command, f flags, format outputformat.OutputFormat, result up.Result, runErr error) error {
	if errors.Is(runErr, up.ErrDeclined) || errors.Is(runErr, up.ErrEnvCreated) {
		// The gate said no. Nothing was deployed, so there is no endpoint to
		// print and no envelope to emit: falling through to render would
		// print the endpoint of a workload this run deliberately left alone.
		// A secret --sync-env re-sent before the plan was shown is in the
		// store all the same, and the warning about it stands.
		warnSecretStillServing(cmd.ErrOrStderr(), result, f)

		return runErr
	}

	runErr = explainInterrupt(runErr, result)

	if runErr != nil && !reportable(result) {
		return runErr
	}

	if err := render(cmd, f, format, result, runErr != nil); err != nil {
		return err
	}

	return runErr
}

// explainInterrupt turns "interrupted" into something worth reading.
//
// Stopping the wait does not stop the deploy: whatever the platform was asked
// to do before the keystroke — build, create, start, roll — goes on whether or
// not anybody is watching, so the one thing the user needs to know is that
// what they abandoned may still be happening and where to look for how it
// ended. Saying only "interrupted" would read as though pressing Ctrl-C had
// called it off.
//
// "Anything already submitted" rather than "this rollout", because the
// interrupt can land before anything was: during the settle before planning,
// or mid-build on a first deploy. The result cannot say which — a roll records
// its action after the wait, not after the POST — so the sentence is true of
// every case rather than specific to the common one, and the wrapped error
// says the rest. Where to look follows the ids in hand: the workload when
// there is one, the build when only a build exists yet. The build hint
// carries the artifact id too: the one-argument form resolves the artifact
// from the current directory, which is not the project's when the deploy
// was given --dir, so the hint would fail or name another project's build.
func explainInterrupt(runErr error, result up.Result) error {
	if !up.Interrupted(runErr) {
		return runErr
	}

	where := "dr workload status"

	switch {
	case result.WorkloadID != "":
		where += " " + result.WorkloadID
	case result.BuildID != "" && result.ArtifactID != "":
		where = "dr artifact build logs " + result.ArtifactID + " " + result.BuildID
	case result.BuildID != "":
		where = "dr artifact build logs " + result.BuildID
	}

	return fmt.Errorf("stopped waiting; anything already submitted carries on at the platform. "+
		"Check '%s' for where it got to: %w", where, runErr)
}

// resolveDir defaults --dir to where the shell is standing.
//
// A flag that names something other than a directory is refused here rather
// than left to the manifest search, which knows the path but not that a flag
// supplied it: the same typo told `dr workload delete` which flag to blame, and
// the two commands are printed at each other often enough that answering it
// differently is its own small confusion.
func resolveDir(dir string) (string, error) {
	return idargs.ProjectDir(dir)
}

// checkFlags refuses what the flags cannot mean.
//
// --workload-id and --name are the two people reach for out of habit. Binding
// a manifest to a workload is setup's job, and doing it here would mean two
// places that decide what a project deploys to.
//
// --promote with --detach is the one contradictory pair: a version is
// promoted only once the workload serving it is running, and --detach returns
// before that, so accepting both would drop the promotion in silence and hand
// back an artifact the caller believes is permanent.
func checkFlags(cmd *cobra.Command, f flags) error {
	for _, flag := range []string{"workload-id", "name"} {
		if cmd.Flags().Changed(flag) {
			env, err := idargs.EnvFlag(cmd)
			if err != nil {
				return err
			}

			return fmt.Errorf(
				"--%s is not a flag of this command: which workload a project deploys to is recorded in "+
					"%s. Use 'dr workload config%s --%s ...' to set it",
				flag, manifest.FileNameFor(env), manifest.EnvFlag(env), flag)
		}
	}

	// Before anything, the setup wizard included, so a typo costs nothing.
	if cmd.Flags().Changed("use-case-id") {
		if _, err := usecase.ParseID(f.useCaseID); err != nil {
			return fmt.Errorf("invalid --use-case-id: %w", err)
		}
	}

	if f.detach && f.promote {
		return errors.New(
			"--promote cannot be combined with --detach: a version is promoted only after the workload serving it is running")
	}

	return nil
}

// rollConfirm is how a locked production roll gets its answer, and nil when
// there is nobody to ask or the answer is already in. --yes is that answer,
// DATAROBOT_CLI_NON_INTERACTIVE is the same answer by another name, and a run
// with no terminal has nobody to give one.
//
// yes rather than the run's wider non-interactive signal, deliberately.
// `--output-format json` also suppresses the wizard, but it says how to format
// stdout rather than that production may be rolled without a word, and on a
// terminal somebody is still standing there; the question survives for them.
// The question and its answer never touch stdout, so a run that asks still
// emits exactly one document. This is the reason the help above names json as
// a signal for the setup while saying the locked-roll question outlives it.
func rollConfirm(cmd *cobra.Command, yes bool, stdin *bufio.Reader) func(question, want string) (bool, error) {
	if yes || !isStdinTerminalFn() {
		return nil
	}

	return typedConfirm(cmd, stdin)
}

// applyConfirm is the opt-in y/N gate behind --confirm, and nil when there is
// nobody to answer it. Suppressed, not refused: a run that cannot be asked
// behaves as if the flag was not given. --yes is already the answer, -o json
// means nobody is reading, DATAROBOT_CLI_NON_INTERACTIVE says the same, and
// a piped stdin or a redirected stderr leaves no terminal to ask on;
// refusing the combination would break a scripted caller to protect a
// default that suppression already keeps safe. The .env question in the same
// run refuses instead, because it guards a write to the tenant that --yes
// alone does not consent to; this one guards a deploy --yes does consent to.
// There is deliberately no cobra mutual exclusivity with --yes for the same
// reason.
//
// The question goes to stderr and the answer comes from stdin, like the typed
// confirm below: stdout is the endpoint, or one JSON document, and a question
// printed into it would break whatever is parsing it.
func applyConfirm(cmd *cobra.Command, confirm, nonInteractive bool, stdin *bufio.Reader) func(string) (bool, error) {
	if !confirm || nonInteractive {
		return nil
	}

	return func(question string) (bool, error) {
		fmt.Fprintf(cmd.ErrOrStderr(), "? %s (y/N) ", question)

		// The run's one reader, for the same reason typedConfirm reads it: a
		// fresh reader would start empty behind whatever the question before
		// this one buffered.
		line, err := stdin.ReadString('\n')
		if err != nil && line == "" {
			if !errors.Is(err, io.EOF) {
				return false, fmt.Errorf("cannot read the answer: %w", err)
			}

			return false, nil
		}

		// The default is no, so an enter pressed twice in a row, a stray
		// keystroke and a closed pipe can never deploy on their own.
		answer := strings.ToLower(strings.TrimSpace(line))

		return answer == "y" || answer == "yes", nil
	}
}

// typedConfirm asks a question that only the exact expected word answers.
//
// It goes to stderr and reads a single line, like everything else the deploy
// says: stdout is the endpoint, or one JSON document, and a question printed
// into it would break whatever is parsing it. A y/n would not do here, since
// the one thing this is asked about is rolling production.
//
// The deploy calls it only on an interactive run, so it never has to decide
// whether prompting is allowed. An answer that cannot be read at all is a no,
// which leaves the workload running what it was running.
func typedConfirm(cmd *cobra.Command, stdin *bufio.Reader) func(question, want string) (bool, error) {
	return func(question, want string) (bool, error) {
		fmt.Fprint(cmd.ErrOrStderr(), question)

		// The run's one reader rather than a fresh one over the same stdin. A
		// buffered read keeps whatever it took past the line it returned, so a
		// reader built here would start empty and the env question before this
		// one would already have eaten the roll's answer out of a pasted or
		// typed-ahead pair of lines.
		line, err := stdin.ReadString('\n')
		if err != nil && line == "" {
			if !errors.Is(err, io.EOF) {
				return false, fmt.Errorf("cannot read the answer: %w", err)
			}

			return false, nil
		}

		return strings.TrimSpace(line) == want, nil
	}
}

// reportable says whether a failed run left behind anything worth printing.
// A failure after the workload exists still reports it: losing the id because
// the wait timed out is how a deploy becomes unfindable. A build that failed
// before any workload existed is the same problem, since the build id is the
// only way back to the logs that say why. With no id at all an envelope of
// empty strings would be noise.
func reportable(result up.Result) bool {
	return result.WorkloadID != "" || result.BuildID != ""
}

// terminated reports that the workload this run is about is not coming back.
//
// Status rather than Plan.State, and deliberately: the plan's state is what was
// found before the run acted, so a deploy that started a workload which then
// died reads as "stopped" there and as "terminated" here. Status is the last
// thing known about the workload, which is the question both callers are
// actually asking.
//
// The predicate lives in internal/workload rather than as a comparison here,
// because the value being matched arrives by two routes -- the platform's own
// status on a live read, and State.String() on a refusal -- and a literal in
// this package would be relying on those two agreeing by coincidence.
func terminated(result up.Result) bool {
	return workload.IsTerminatedWorkloadStatus(result.Status)
}

// draftIsServing reports whether this run left, or would leave, a draft
// artifact serving. A workload on a draft is stopped eight hours after it
// starts running, whatever it is serving, and the deploy output never said so.
//
// Result.Locked is the whole signal. It starts as the status of the artifact
// the workload is already running and is only ever flipped true by an actual
// lock, so its negation covers every path a deploy can take: create, roll,
// retune, start, and a run that changed nothing.
//
// The three refusals, in order:
//
//   - A failed run says nothing, unless the failure came after it started the
//     workload. The error is usually what the reader needs and "your broken
//     deploy is also temporary" buries it; but a deploy onto a stopped
//     workload starts it before it rolls, so a run that fails after that has
//     itself put a draft on the air and started the eight hours. Saying
//     nothing there leaves a workload running that the reader believes was
//     never touched.
//   - --promote says nothing, because the run is the remedy. This also covers
//     a --promote whose lock failed, where the returned error names the artifact
//     and explains the state better than a generic warning would.
//   - A locked artifact is permanent, which is the whole point of locking.
//
// Then a dry run always qualifies, because a first deploy has no workload id
// to check and previewing a first deploy is exactly who this is for; and a
// real run qualifies once it has a workload, the same guard nextSteps uses.
//
// The one shape live state cannot answer, a manifest bound by artifact id
// creating a workload that does not exist yet, is settled before the result
// gets here: see bindLocked in internal/workload/up. Without it a promotion
// of a locked artifact onto a fresh workload would be called temporary and
// then advised to lock what is already locked.
//
// Whether to warn is all this decides. What the warning says depends on what
// the plan found, which draftWording works out.
func draftIsServing(f flags, result up.Result, failed bool) bool {
	if f.promote || result.Locked {
		return false
	}

	if failed {
		// Action is what this run actually did, not what it wanted, so it says
		// "started" only when the start went through. A run that failed before
		// that changed nothing and has nothing to warn about.
		//
		// A start that went through has put a draft on the air only if the
		// platform says the workload is running or on its way up, so those are
		// the statuses asked for rather than the failures ruled out. Anything
		// else is running nothing, and the clock this warns about is not
		// ticking: errored came up and failed, and a wait that gave up on a
		// workload still reading stopped never saw the start take.
		//
		// Terminated is the end of its life, where the remedy would be a lock
		// on the artifact of something that is never coming back. followUps
		// drops its whole list for that state, and the two must agree: a
		// warning with no follow-ups reads as advice the command forgot to
		// give.
		return result.Action == up.ActionStarted &&
			(workload.IsRunningWorkloadStatus(result.Status) || workload.IsStartingWorkloadStatus(result.Status))
	}

	return f.dryRun || result.WorkloadID != ""
}

// planEnvelope picks the plan's machine shape. --diff adds the structured
// diff section to the same document; without the flag the envelope keeps the
// exact shape it had before the flag existed, so a consumer that never asked
// for a diff never has to learn about one.
func planEnvelope(p up.Plan, diff bool) up.PlanJSON {
	if diff {
		return p.JSONWithDiff()
	}

	return p.JSON()
}

func render(cmd *cobra.Command, f flags, format outputformat.OutputFormat, result up.Result, failed bool) error {
	// Above the envelope, because a rotation this deploy could not finish is
	// true of the workload whatever the output format, and the JSON return
	// below ends the function. It writes to stderr only, so stdout stays the
	// envelope and nothing else.
	warnSecretStillServing(cmd.ErrOrStderr(), result, f)

	if format == outputformat.OutputFormatJSON {
		return outputformat.PrintJSONEnvelope(cmd.OutOrStdout(), "up", upResult{
			Environment:   idargs.EnvName(f.env),
			WorkloadID:    result.WorkloadID,
			Name:          result.Name,
			Status:        result.Status,
			Endpoint:      result.Endpoint,
			ArtifactID:    result.ArtifactID,
			BuildID:       buildID(result.BuildID),
			Action:        result.Action,
			Locked:        result.Locked,
			Plan:          planEnvelope(result.Plan, f.diff),
			UseCaseID:     useCaseID(result.UseCaseID),
			UseCaseLinked: result.UseCaseLinked,
			Env: envJSON{
				KeysAdded:      result.Env.KeysAdded,
				ValuesUpdated:  result.Env.ValuesUpdated,
				NamesRemoved:   result.Env.NamesRemoved,
				SecretsRotated: result.Env.SecretsRotated,
				SecretsFailed:  result.Env.SecretsFailed,
				SecretsPending: result.Env.SecretsPending,
				Literals:       envLiterals(result.Env.Literals),
			},
		})
	}

	draft := draftIsServing(f, result, failed)

	if f.dryRun {
		// A dry run that failed says nothing of its own. The error explains
		// itself, and the footer's calm "nothing was changed" sitting above it
		// reads as a preview that went to plan; a refused deploy is exactly the
		// case, since the plan it just printed is disclaimed rather than
		// promised. draftIsServing already withholds the warning for the same
		// reason, so there is nothing left to print here either.
		if failed {
			return nil
		}

		fmt.Fprintln(cmd.ErrOrStderr(), "\nDry run: nothing was changed.")
		draftWarning(cmd.ErrOrStderr(), draft, result, f)

		return nil
	}

	// stdout carries the endpoint and nothing else, so it can be piped. The
	// label goes to stderr with no newline, so a terminal shows one sentence
	// while `dr workload up | xargs curl` still receives the bare URL.
	//
	// render also runs on a failed deploy that got far enough to have an
	// endpoint, and a tick above an error reads as though both happened, so
	// the mark is only claimed when the run is actually a success.
	if result.Endpoint != "" {
		mark := tui.SuccessStyle.Render("✓")
		if failed {
			mark = " "
		}

		fmt.Fprintf(cmd.ErrOrStderr(), "\n  %s Workload endpoint: ", mark)
		fmt.Fprintln(cmd.OutOrStdout(), result.Endpoint)
	}

	draftWarning(cmd.ErrOrStderr(), draft, result, f)
	nextSteps(cmd.ErrOrStderr(), result, wapi.Target{Dir: f.dir, Env: f.env}, draft, failed)

	return nil
}

// draftWarning says that what this run deployed, or would deploy, has a clock
// on it, and how to stop that being true.
//
// The eight hours is the platform's own published figure, carried in the
// OpenAPI description of an artifact's status, and behind it a hardcoded
// constant rather than anything a cluster or a user can vary. Printing it is
// therefore safe in a way that guessing at a policy would not have been.
//
// The clause about use is not padding. The sweep selects on how long the
// workload has been running, never on whether it has served anything, so
// calling this an inactivity timeout would mislead exactly the person who
// shares an endpoint and keeps using it. Nothing deletes the draft artifact
// itself; only the running workload is stopped, which is why this warns about
// the workload rather than the artifact.
//
// The remedy is named inline rather than left to nextSteps, because a dry run
// returns before nextSteps ever gets to speak and would otherwise state a
// problem with no remedy attached.
func draftWarning(w io.Writer, draft bool, result up.Result, f flags) {
	if !draft {
		return
	}

	headline, remedy := draftWording(result, f)

	fmt.Fprintf(w, "\n  %s %s\n", tui.WarnStyle.Render("⚠"), tui.WarnStyle.Render(headline))

	// One sentence per line, and rendered a line at a time. Wrapping prose to a
	// fixed width breaks it mid-clause at whatever column the source happened to
	// end on, and lipgloss pads a multi-line string out to its widest line,
	// leaving trailing spaces on every other one.
	for _, line := range []string{
		"Draft workloads are stopped after 8 hours, whether or not they are in use.",
		remedy,
	} {
		fmt.Fprintf(w, "    %s\n", tui.HintStyle.Render(line))
	}
}

// draftWording picks the warning's subject and tense from whether the workload
// is actually running, rather than from --dry-run or from what the run set out
// to do. Result.Status is the platform's last word on the workload this project
// is bound to, looked up by id: the live read a preview plans against, updated
// by every wait a real run does and by the answer to a request --detach did not
// wait on.
//
// Only a running workload is told it is running a draft. Its eight hours are
// counting, so the remedy is a command to run. A real run whose workload is not
// running has either just had its create or start requested by --detach, or
// failed while the platform still had it on its way up, since draftIsServing
// turns the rest away; it says it is starting, and gets the same command.
//
// --detach returns before the deploy finishes, and a lock is refused while the
// platform is still replacing the workload, so a detached run that did
// something is told to lock when the deploy finishes rather than now. After a
// detached roll the headline still says running: what serves until the swap
// lands is a draft too, or there would be no warning.
//
// Every other preview describes what its deploy would do, and the eight hours
// would start with that deploy, so it offers the flag for it rather than a
// command for afterwards. That includes a stopped workload, which exists but
// is running nothing until the deploy starts it.
//
// A create has no workload yet to be the subject, so it names the deploy. It
// says a workload on a draft artifact rather than a new draft artifact because
// a create does not always make one: a linked project, or a manifest naming an
// artifact by id, comes up on the one already there.
//
// The command carries the --dir that reaches the project, the same one the
// Next: block carries, so the two never name different workloads.
func draftWording(result up.Result, f flags) (headline, remedy string) {
	promote := "dr workload promote" + projectAt(f.dir, result.ProjectDir) + manifest.EnvFlag(f.env)
	command := "Run '" + promote + "' to version the artifact and make it permanent."

	if !f.dryRun && f.detach && !up.ReplacesNothing(result.Action) {
		command = "When this deploy finishes, run '" + promote + "' to version the artifact and make it permanent."
	}

	if workload.IsRunningWorkloadStatus(result.Status) {
		return "This workload is running a draft artifact.", command
	}

	if !f.dryRun {
		return "This workload is starting on a draft artifact.", command
	}

	flag := "Add --promote to version the artifact and make it permanent."

	if result.Action == up.ActionCreated {
		return "This deploy would create a workload on a draft artifact.", flag
	}

	return "This workload would run a draft artifact.", flag
}

// nextSteps lists what to run against the workload this deploy just touched,
// on stderr so the endpoint on stdout stays pipeable. Nothing is printed when
// there is nothing worth running: see followUps.
func nextSteps(w io.Writer, result up.Result, t wapi.Target, draft, failed bool) {
	tui.PrintNextSteps(w, followUps(result, t, draft, failed)...)
}

// projectAt is the --dir that reaches the project this run deployed, from
// where the command was run. The one the run was given does, as long as the
// project sits at or above it, since that is where the manifest search looks.
// Otherwise it names the project itself: the setup wizard can write the
// manifest into a directory below, and the deploy follows it there while a
// bare follow-up would search upward from the old one and miss it.
func projectAt(dir, projectDir string) string {
	if projectDir == "" {
		return manifest.DirFlag(dir)
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		return manifest.DirFlag(projectDir)
	}

	if rel, err := filepath.Rel(projectDir, abs); err == nil &&
		rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return manifest.DirFlag(dir)
	}

	return manifest.DirFlag(projectDir)
}

// followUps is what is worth running against this workload now, empty when
// nothing is. A run that produced no workload is the first such case: a list of
// commands that all name a workload is no help to someone who has not got one.
//
// The commands carry no id. A successful deploy leaves the manifest bound, so
// they resolve from the project directory, and --dir carries a deploy whose
// project is somewhere a search from here would not look: see projectAt.
//
// A failed run is the exception, and takes the id instead. One of its shapes is
// a workload created whose id could not be written back, where the binding the
// bare commands need is exactly what is missing; printing them bare would hand
// the reader commands that cannot run. It is also what keeps reportable's
// promise that a deploy which failed late is still findable.
//
// A failed run also loses two of the lines, for the reason the endpoint's tick
// is dropped on the same run. 'stop' is not a next step for a deploy that did
// not land, and neither is promote: a deploy onto a stopped workload starts it
// before it rolls, so a run that fails after that really has put a draft on the
// air, but locking a version this run could not finish is not the remedy for
// it, and draftWarning names the command inline for anyone who decides
// otherwise. What survives is logs and status, which are the
// right pair for an errored workload, a wait that timed out and a rollout that
// never completed, and which carry the id that the errors naming those same
// commands do not.
//
// A terminated workload gets nothing. None of the three mean anything against
// something that is not coming back, and the refusal already names
// 'dr workload delete', which is the only command that helps. Asked through
// terminated rather than through IsWorkloadErrorStatus, which also covers
// errored: errored is exactly where logs and status earn their place.
//
// A draft deploy trades the stop line for --promote, and puts it first so it sits
// directly under the warning that explains why it is there. Someone who wants
// to switch a workload off goes looking for the command; someone whose workload
// switches itself off does not know there is anything to look for, and this
// list is the one place they will read either way.
func followUps(result up.Result, t wapi.Target, draft, failed bool) []tui.NextStep {
	if result.WorkloadID == "" {
		return nil
	}

	at := projectAt(t.Dir, result.ProjectDir) + manifest.EnvFlag(t.Env)
	if failed {
		at = " " + result.WorkloadID
	}

	// No build-logs line on any of these paths. It needs an artifact id as well
	// as a build id, and on a roll the two deliberately belong to different
	// artifacts: BuildID is the candidate's, ArtifactID stays on the version
	// still serving until the swap lands. Pairing them would send the reader to
	// a 404 at exactly the moment they need the logs. The error from a failed
	// build already names the right pair.
	logs := tui.NextStep{Command: "dr workload logs" + at, Description: "View the container logs"}
	status := workload.StatusStep(at)

	if failed {
		if terminated(result) {
			return nil
		}

		return []tui.NextStep{logs, status}
	}

	if draft {
		return []tui.NextStep{
			{Command: "dr workload promote" + at, Description: "Version the artifact to make it permanent"},
			logs, status,
		}
	}

	return []tui.NextStep{
		logs, status,
		{Command: "dr workload stop" + at, Description: "Stop the workload, retaining its version"},
	}
}
