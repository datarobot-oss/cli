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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/datarobot/cli/internal/drapi"
	"github.com/datarobot/cli/internal/log"
	"github.com/datarobot/cli/internal/workload"
	"github.com/datarobot/cli/internal/workload/ignore"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/sync"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/datarobot/cli/internal/workload/wizard"
	"github.com/datarobot/cli/tui"
)

// Test seams. The deploy is mostly network, and the tests are not.
var (
	runWizardFn          = wizard.Run
	createWorkloadFn     = workload.CreateWorkload
	waitWorkloadFn       = workload.WaitForWorkload
	waitSteadyFn         = workload.WaitForSteadyWorkload
	listWorkloadsFn      = workload.ListWorkloads
	startWorkloadFn      = workload.StartWorkload
	createArtifactFn     = workload.CreateArtifact
	copyArtifactFn       = workload.CloneArtifact
	deleteArtifactFn     = workload.DeleteArtifact
	recordBuiltFn        = recordBuiltVersion
	updateArtifactSpecFn = workload.UpdateArtifactSpec
	getArtifactFn        = workload.GetArtifact
	lockArtifactFn       = workload.LockArtifact
	promoteWorkloadFn    = workload.PromoteWorkload
	triggerBuildFn       = workload.TriggerArtifactBuild
	waitBuildFn          = workload.WaitForBuild
	hasLogsFn            = workload.BuildLogsAvailable
	newBuildLogTailFn    = workload.NewBuildLogTail
	listBuildsFn         = workload.ListArtifactBuilds
	getCredentialFn      = workload.GetCredential
	findCredentialFn     = workload.FindCredentialNamed
	activeReplacementFn  = workload.GetActiveReplacement
	guardReplacementFn   = workload.RefuseActiveReplacement
	activeProtonFn       = workload.ActiveProton
	getExecEnvFn         = workload.GetExecutionEnvironment
	startReplacementFn   = workload.StartReplacement
	waitReplacementFn    = workload.WaitForReplacement
	updateSettingsFn     = workload.UpdateWorkloadSettings
	writeWorkloadIDFn    = manifest.WriteWorkloadID
	codeChangeFn         = defaultCodeChange
	projectLinkedFn      = wapi.Target.Exists
	loadProjectFn        = wapi.Target.LoadConfig
	initProjectFn        = wapi.Initialize
	saveProjectFn        = wapi.Target.SaveConfig
	patchCodeRefFn       = workload.PatchArtifactCodeRef
	syncProjectFn        = defaultSync

	// buildLogSettleBudget is how long a failed build's stream waits for
	// its last lines.
	buildLogSettleBudget = workload.BuildLogSettleTimeout
)

// ErrDeclined is what a run answers when the user said no, to --confirm or to
// the question about a missing workload. It is returned before the first
// deploying branch runs, so a caller can treat it as "nothing was deployed"
// rather than as a failure partway through one: nothing was locked, and the next
// run starts where this one did. A --sync-env re-send or a manifest the wizard
// wrote before the question stands.
var ErrDeclined = errors.New("declined: nothing was deployed")

// Options is everything a run needs from its caller.
type Options struct {
	// Target is the environment to deploy. Its Dir is where to start looking
	// for the manifest: the search walks upward from here. Its Env selects
	// .datarobot.<Env>.yaml and that environment's own state, and "" is the
	// default environment, .datarobot.yaml.
	Target wapi.Target

	// ChooseMissing is asked once when the install does not have the file's
	// workloadId: it gets the id and the manifest path, and returns what to do,
	// with the environment name for MissingNewEnv. Nil recreates the workload,
	// which is what a run with nobody to ask does. A dry run never asks.
	ChooseMissing func(workloadID, path string) (MissingChoice, string)

	// NonInteractive forbids prompting. With no manifest the setup answers
	// itself from the project, the way `dr workload config --yes` does, and
	// writes the file before the deploy reads it.
	NonInteractive bool

	// DryRun stops after the plan.
	DryRun bool

	// Diff renders the plan as a unified diff instead of the summary list:
	// the same plan, laid out leaf by leaf with context around what moves.
	// It changes how the plan is shown and nothing else -- the dry-run
	// return and every apply branch read the plan exactly as they do
	// without it, so a diff run and a summary run mutate the same things.
	Diff bool

	// Detach returns once the apply is requested, skipping the waits.
	Detach bool

	// ForceBuild rebuilds the image even when the working tree matches what
	// was last synced. The deploy skips a build it believes would produce the
	// image already on the artifact; this is the way to say it is wrong,
	// which it can be when code reached the artifact through
	// `dr artifact code sync` rather than through a deploy.
	ForceBuild bool

	// Confirm asks the user a question that only typing want exactly may
	// answer. It is used once, before rolling a locked production version,
	// and nil when there is no terminal to ask on. Reading the answer is the
	// caller's job because only it knows where the user's input comes from.
	Confirm func(question, want string) (bool, error)

	// SpecFile is a prepared spec the first deploy's setup takes its answers
	// from. Refused once a manifest exists: the file is the manifest then.
	SpecFile string

	// ConfirmApply is the opt-in y/N gate behind --confirm, and nil when
	// nobody is to be asked. It is separate from Confirm: that one is the
	// locked-production question only the exact workload name answers, and
	// this one is the ordinary "apply this?" asked of every run the flag was
	// given to. The deploy calls it once, after the plan is printed and
	// before the first mutating branch, and a no stops the run with
	// ErrDeclined. Reading the answer is the caller's job because only it
	// knows where the user's input comes from.
	ConfirmApply func(question string) (bool, error)

	// Lock makes the artifact that ends up live immutable and permanent.
	// Locking is one-way, so it happens last, only after the workload is
	// actually serving: locking something that never came up would leave an
	// undeletable artifact behind.
	//
	// It is about the end state, not about what this run happened to do. A
	// deploy that mints no version still locks the one that is serving, which
	// is what a start and a sizing change both do. The alternative would be a
	// flag that sometimes locks and sometimes does not depending on which
	// fields the file moved, and the run would have to be read to know which.
	Lock bool

	// SyncEnv is the .env re-entry `dr workload config` takes, offered here
	// because the first run of this command already does it: with no manifest
	// `up` is the wizard, and the wizard reads .env, classifies it and mints
	// the credentials. Without it the second run is the only one that cannot,
	// which makes the file the deploy reads something you have to leave the
	// command to change.
	//
	// Opt-in, and that is what keeps a deploy a function of the committed
	// repo: a run without it changes neither file and sends nothing from .env,
	// so a fresh CI clone with no .env deploys exactly what your laptop
	// deploys. The file is still read, for the notice that says the two have
	// parted.
	SyncEnv bool

	// ConfirmEnv is shown what the sync would do and answers whether to do it,
	// nil when there is nobody to ask. It reaches the wizard unchanged: the
	// deploy has no opinion about the question, only about when it is safe to
	// put one in front of somebody.
	ConfirmEnv func() (bool, error)

	// ConfirmDelete is the wizard's question about a credential the sync made
	// redundant, passed through for the same reason.
	ConfirmDelete func(name string) bool
	// ConfirmReuse is the wizard's question about a secret whose credential
	// name is already taken, passed through for the same reason.
	ConfirmReuse wizard.ReuseFunc

	// PollInterval and PollTimeout tune the waits.
	PollInterval time.Duration
	PollTimeout  time.Duration

	// Stderr takes the plan and the progress. Never stdout: that belongs to
	// the endpoint, or to one JSON document.
	Stderr io.Writer

	// Spinner is true only when Stderr is the terminal the user is watching.
	Spinner bool

	// UseCaseID is --use-case-id as typed, "" when it was not passed. The
	// workload is linked to it, or to the manifest's useCaseId without it;
	// the two have to agree when both are set.
	UseCaseID string
}

// Result is what happened, and the material for the JSON envelope.
type Result struct {
	Plan Plan

	WorkloadID string
	Name       string
	Status     string
	Endpoint   string
	ArtifactID string
	Action     string
	Locked     bool

	// BuildID names the image build this run ran, empty when it ran none:
	// either the manifest points at a published image, or the one already on
	// the artifact was still current. A build that failed still sets it, so
	// the caller can say which logs to read.
	BuildID string

	// ProjectDir is the directory holding the manifest this run deployed,
	// empty when it failed before finding one. It is not always the one the
	// command was pointed at: the manifest search walks upward, and the setup
	// wizard can write the project into a directory below, where a bare
	// follow-up command could not find it.
	ProjectDir string

	// Environment is the named environment the run acted in, "" for the
	// default. It differs from Options.Target.Env when the run moved to a new
	// environment.
	Environment string

	// Env is what --sync-env did to the manifest before
	// the plan was computed, zero when neither was asked for. The counts
	// travel because a rotation is the one edit the plan cannot show: it
	// changes no file, so a run that re-sent a secret and deployed nothing
	// would otherwise report itself as a deploy that did nothing at all.
	Env EnvEdit

	// Sync is the size of the code sync this run ran, zero when it ran none.
	// It is for telemetry, which sizes the sync limits from it.
	Sync sync.Size

	// UseCaseID is the Use Case the run was asked to link the workload to, by
	// --use-case-id or by the manifest's useCaseId, "" when it was asked for
	// none. It is set before the first request, so a run that fails before
	// its plan still reports what it was asked for.
	UseCaseID string

	// UseCaseLinked reports that this run added the link to a workload that
	// already existed. It is set as soon as the link is made, so a run that
	// then failed to build or roll still says the link is in place.
	UseCaseLinked bool
}

// EnvEdit is the .env re-entry's side of a deploy.
type EnvEdit struct {
	KeysAdded      int
	ValuesUpdated  int
	NamesRemoved   int
	SecretsRotated int
	SecretsFailed  int
	SecretsPending int

	// Literals names the variables this run left in the manifest in the
	// clear, the same list `dr workload config` reports for the same edit.
	Literals []string
}

// Interrupted reports a wait the user stopped, whether by the keystroke the
// terminal UI catches or by the signal a piped run gets. Both mean the same
// thing to a deploy — nobody is waiting for this any more — and neither is a
// verdict on the rollout, which carries on platform-side either way.
//
// Exported because the command turns it into the sentence the user reads, and
// two places answering "was this interrupted" differently is how the summary
// and the exit code come to disagree.
func Interrupted(err error) bool {
	return errors.Is(err, tui.ErrInterrupted) || errors.Is(err, context.Canceled)
}

// Run reads, plans, and applies as much of the plan as this release can.
func Run(ctx context.Context, opts Options) (Result, error) {
	dir, err := filepath.Abs(opts.Target.Dir)
	if err != nil {
		return Result{}, fmt.Errorf("cannot resolve %s: %w", opts.Target.Dir, err)
	}

	opts.Target.Dir = dir

	loaded, err := load(opts)
	if err != nil {
		return Result{}, err
	}

	// Before any request. On a project that already has its file, load ran
	// the same check before --sync-env re-sent anything, so a disagreement
	// with the file costs nothing there either.
	loaded, useCaseID, err := withUseCase(loaded, opts.UseCaseID)
	if err != nil {
		return Result{ProjectDir: loaded.Target.Dir, Environment: loaded.Target.Env, Env: loaded.Env}, err
	}

	// What a failure between here and the plan still has to report. The
	// binding travels because losing the id is how a deploy becomes
	// unfindable; the .env counts travel because that edit has already
	// happened. A rotation in particular leaves no file behind, so a failure
	// that dropped it would let the next bare run call the workload up to date
	// while it goes on serving the old value.
	early := Result{
		WorkloadID:  loaded.WorkloadID(),
		ProjectDir:  loaded.Target.Dir,
		Environment: loaded.Target.Env,
		Env:         loaded.Env,
		UseCaseID:   useCaseID,
	}

	live, err := lookSettled(ctx, loaded.WorkloadID(), opts)
	if err != nil {
		return early, err
	}

	code, err := codeChangeFn(loaded, live)
	if err != nil {
		return early, err
	}

	noteIgnoreFile(code, opts)

	plan, err := planFor(loaded, live, code, opts)
	if err != nil {
		return early, err
	}

	plan.UseCase, err = planUseCase(plan, live.WorkloadID, useCaseID, loaded.Compiled.Payload, opts.DryRun)
	if err != nil {
		return early, err
	}

	result := Result{
		Plan:       plan,
		WorkloadID: boundID(live),
		Name:       name(loaded, live),
		Status:     plan.State.String(),
		Endpoint:   live.Endpoint,
		ArtifactID: live.ArtifactID,
		// Action records what this run did, not what the plan wanted, so it
		// starts at "nothing" and each path below sets its own once it has
		// acted. Seeding it from the plan reported a mutation for every run
		// that failed before attempting one, including the two returns just
		// below this. What was wanted stays readable under plan.action.
		Action:      ActionUnchanged,
		Locked:      live.Locked,
		ProjectDir:  loaded.Target.Dir,
		Environment: loaded.Target.Env,
		// What the .env flags did before any of this, so a run that re-sent a
		// secret and found nothing else to do can say so: that edit changes no
		// file and appears in no plan.
		Env: loaded.Env,

		UseCaseID: useCaseID,
	}

	if err := bindLocked(loaded, plan, &result); err != nil {
		return result, err
	}

	if err := announce(loaded, live, plan, result, opts); err != nil {
		return result, err
	}

	noteUnusedForce(plan, opts)

	return carryOut(ctx, loaded, live, plan, result, opts)
}

// carryOut is everything a run does once the plan has been shown: stop for a
// dry run, ask the confirm gate, then act on the plan through whichever path
// applies. It is its own step because the ordering here is the contract the
// --confirm gate rests on: the review is printed before the question is asked,
// and the question is answered before the first mutation is attempted.
func carryOut(ctx context.Context, loaded Loaded, live Live, plan Plan, result Result, opts Options) (Result, error) {
	if opts.DryRun {
		// The one run whose action is the plan's: it stops here, so printing
		// the plan is the whole of what it did.
		result.Action = plan.Action()

		return result, nil
	}

	if err := confirmGate(plan, result, opts); err != nil {
		return result, err
	}

	var err error

	switch {
	case plan.Empty():
		result, err = lockOnly(loaded, live, result, opts)
	case plan.Action() == ActionLinked:
		result, err = linkOnly(loaded, live, plan, result, opts)
	default:
		result, err = apply(ctx, loaded, live, plan, result, opts)
	}

	// After either path, failed or not: a roll moves result.ArtifactID onto the
	// new version only once it has seen the rollout promote it, so it never
	// names a version a swap was merely asked for.
	clearServedRollout(loaded.Target, result.ArtifactID)

	return result, err
}

// keepInPlace drops the in-place path when the project pushes code to another
// artifact; the build path knows how to pick that leftover up.
func keepInPlace(loaded Loaded, live Live, plan Plan) Plan {
	if !plan.InPlace || !plan.Code.Applies {
		return plan
	}

	if linked := linkedArtifact(loaded.Target); linked != "" && linked != live.ArtifactID {
		plan.InPlace = false
	}

	return plan
}

// linkedArtifact is the artifact this project pushes to, "" when it is not
// linked or the link cannot be read.
func linkedArtifact(t wapi.Target) string {
	if !projectLinkedFn(t) {
		return ""
	}

	cfg, err := loadProjectFn(t)
	if err != nil {
		return ""
	}

	return cfg.ArtifactID
}

// noteStaleGeneration rerolls a running draft whose artifact changed after the
// serving generation was launched: an in-place write that never rolled out
// leaves the file and the artifact agreeing while the workload runs the old
// spec. A read that fails is logged and the plan left as it was.
func noteStaleGeneration(live Live, plan Plan) Plan {
	if !staleCheckApplies(live, plan) {
		return plan
	}

	active, err := activeProtonFn(live.WorkloadID)
	if err != nil {
		log.Debug("cannot read the serving generation; planning on the documents alone",
			"workload_id", live.WorkloadID, "err", err)

		return plan
	}

	if !generationPredates(active, live) {
		return plan
	}

	return plan.rerolling("the artifact was changed after the generation serving it started")
}

// staleCheckApplies is the plan and state noteStaleGeneration asks about.
func staleCheckApplies(live Live, plan Plan) bool {
	leavesArtifact := plan.Empty() || plan.Retunes()

	return leavesArtifact && !plan.RebuildsImage() &&
		live.State == StateRunning && !live.Locked && !live.ArtifactUpdatedAt.IsZero()
}

// generationPredates reports that the serving generation was launched before
// the artifact it runs was last changed.
func generationPredates(active *workload.Proton, live Live) bool {
	return active != nil && active.ArtifactID == live.ArtifactID &&
		!active.CreatedAt.IsZero() && active.CreatedAt.Before(live.ArtifactUpdatedAt)
}

// planFor is Build plus the reads Build is kept away from, so its tests can
// stay off the filesystem and the network: the project link, the serving
// generation, and whether the platform can build what the plan asks for.
func planFor(loaded Loaded, live Live, code CodeChange, opts Options) (Plan, error) {
	plan, err := Build(loaded, live, code, opts)
	if err != nil {
		return Plan{}, err
	}

	plan.LinkedArtifact = projectLinkedFn(loaded.Target)
	plan = noteStaleGeneration(live, keepInPlace(loaded, live, plan))

	plan.Unbuildable, err = unbuildableGenerated(loaded, live, plan)
	if err != nil {
		return Plan{}, err
	}

	err = incompatibleBound(live, &plan)

	return plan, err
}

// incompatibleBound is why the platform would refuse to swap the workload
// onto the artifact the file names, "" when it would not. The replacement
// route takes only a version of the running artifact's own repository, and
// a draft and a locked version cannot replace each other; both used to be
// found out at apply time, after a dry run had said the roll would work.
func incompatibleBound(live Live, plan *Plan) error {
	bound := plan.BoundArtifactID
	if bound == "" || live.ArtifactID == "" || bound == live.ArtifactID {
		return nil
	}

	artifact, err := getArtifactFn(bound)
	if err != nil {
		return fmt.Errorf("cannot read artifact %s, which %s names, so nothing was deployed: %w",
			bound, plan.manifestFile(), err)
	}

	plan.BoundRead, plan.BoundLocked = true, artifact.IsLocked()

	if live.RepositoryID != "" && artifact.ArtifactRepositoryID != "" &&
		artifact.ArtifactRepositoryID != live.RepositoryID {
		plan.Incompatible = fmt.Sprintf("artifact %s belongs to repository %s, and workload %s runs %s from repository %s; "+
			"a workload only takes a version of its own repository. Point artifactId in %s at one",
			bound, artifact.ArtifactRepositoryID, live.WorkloadID, live.ArtifactID, live.RepositoryID, plan.manifestFile())

		return nil
	}

	// The other direction is fine: a draft named by a locked workload is
	// locked to match before the swap, which is how production takes its
	// next version.
	if plan.BoundLocked && !live.Locked {
		plan.Incompatible = fmt.Sprintf("artifact %s is locked and workload %s runs a draft, %s; a draft workload cannot take "+
			"a locked version. Run 'dr workload promote %s' to make the version it runs permanent, "+
			"or point artifactId in %s at a draft",
			bound, live.WorkloadID, live.ArtifactID, live.WorkloadID, plan.manifestFile())
	}

	return nil
}

// unbuildableGenerated is why the platform could not build the generated
// image this plan asks for, "" when it could or when the plan builds none.
// Asked before anything is created: the build used to fail only after the
// artifact existed and the code was synced. A bound workload pulling its code
// into a directory with no project files is not judged: the pulled code is
// what the workload last built from.
func unbuildableGenerated(loaded Loaded, live Live, plan Plan) (string, error) {
	if loaded.Manifest.BuildMode() != manifest.BuildModeGenerated || !buildsImage(plan) {
		return "", nil
	}

	detected := wizard.Detect(loaded.Target)
	if seedApplies(loaded, live) && detected.SuspectDir() {
		return "", nil
	}

	if problem := detected.GeneratedBuildProblem(); problem != "" {
		return problem, nil
	}

	id := loaded.Manifest.ExecutionEnvironmentID()
	if id == "" {
		return "", nil
	}

	ee, err := getExecEnvFn(id)
	if err != nil {
		return "", fmt.Errorf("cannot read execution environment %s, so nothing was deployed: %w", id, err)
	}

	return detected.EnvironmentMismatch(ee), nil
}

// buildsImage reports whether the plan has the platform build an image: a
// create, or a roll that mints a version rather than carrying the running
// image over. A resize, a start or a reroll builds nothing, and neither does
// a stale image on its own, which every unlinked project reports.
func buildsImage(plan Plan) bool {
	return plan.Creates || (plan.RollsArtifact() && !plan.InheritsImage)
}

// confirmGate asks the opt-in y/N question --confirm installs, and only when
// answering yes would change something. The gate fires whenever the run would
// otherwise mutate: a plan carrying changes, or an empty one with a --promote
// waiting to make the serving artifact permanent. A wholly empty plan asks
// nothing and returns as it always has: the live-only fields it lists as
// unmanaged are left alone, so there is nothing to consent to. "Empty" is
// therefore measured by pending mutation, not by how quiet the plan looks.
//
// Everything that prints has printed by the time the question is asked, and
// everything that mutates on the platform is still ahead of it. That
// placement is the whole promise: a decline returns ErrDeclined from a run
// that has deployed nothing, and a dry run never gets here at all -- it
// returns above, because a preview is not a mutation to consent to. What
// loading did before the plan, a manifest the wizard wrote or a secret
// --sync-env re-sent, stands.
func confirmGate(plan Plan, result Result, opts Options) error {
	if opts.ConfirmApply == nil {
		return nil
	}

	// lockOnly is the one mutation an empty plan can still carry out, and
	// only when --promote was passed and the serving artifact is not already
	// locked. Any other empty plan is the "Already up to date" run.
	if plan.Empty() && (result.Locked || !opts.Lock) {
		return nil
	}

	agreed, err := opts.ConfirmApply("Apply this deploy?")
	if err != nil {
		return fmt.Errorf("cannot ask to apply this deploy: %w", err)
	}

	if !agreed {
		return ErrDeclined
	}

	return nil
}

// rendererFor picks how the plan is shown. --diff swaps the renderer and
// nothing else: the plan goes out laid out as a diff rather than summarised,
// and everything below reads it identically either way.
func rendererFor(diff bool) func(io.Writer, Summary, Plan) error {
	if diff {
		return RenderDiff
	}

	return Render
}

// lockOnly is the whole of a --promote run that found nothing else to do.
//
// --promote is about the end state rather than about what this run happened to
// change: the flag says the artifact that ends up live should be permanent,
// and an empty plan means the one already serving is that artifact. Returning
// early on Empty, as this used to, printed "Already up to date" and exited 0
// having locked nothing, which is the wrong answer twice over. It contradicts
// the flag's own help, and it breaks the sequence the draft warning tells
// people to follow: deploy, read the warning, run 'up --promote'. By then there
// is nothing left to change, so the remedy silently did nothing at all.
//
// The live state is checked first because an empty plan is not the same as a
// healthy workload. Only a stopped one is excluded by Empty itself; an errored
// workload with no drift still lands here, and locking cannot be undone, so
// this refuses rather than making something permanent out of something broken.
func lockOnly(loaded Loaded, live Live, result Result, opts Options) (Result, error) {
	if !opts.Lock || result.Locked {
		return result, nil
	}

	if err := lockGuards(loaded, live, result); err != nil {
		return result, err
	}

	return lock(result, newReporter(opts.Stderr, opts.Spinner))
}

// lockGuards is every check that can refuse a lock on a run that rolls
// nothing. A run that also links runs them before the link, so a lock they
// refuse leaves the workload as it was.
func lockGuards(loaded Loaded, live Live, result Result) error {
	if err := lockable(loaded, live, result); err != nil {
		return err
	}

	// A rollout in flight is about to move the workload off the artifact this
	// would make permanent, and locking cannot be undone. deployable does not
	// cover it: the workload reports itself running for the whole of a swap,
	// so the only way to know is to ask.
	return guardRollout(live.WorkloadID, "nothing was changed")
}

// lockable is deployable as a lock sees it. A link-only plan lets an errored
// workload through deployable, because the link touches nothing it runs; a
// lock does, and cannot be undone, so it judges the plan without the link.
// loaded is threaded through for the remedy a refusal names: a terminated
// workload is cleared by `dr workload delete`, and that command only finds
// this project's manifest if the message carries the same --dir the deploy
// was given.
func lockable(loaded Loaded, live Live, result Result) error {
	judged := result.Plan
	judged.UseCase = nil

	return deployable(live, judged, result.Name, dirFlagFor(loaded))
}

// guardRollout refuses to act while a swap is already under way, and gives a
// failure to find out the operation it stopped.
//
// It asks the narrow question rather than the guarded one. The full guard
// spends a second GET disambiguating the replacement route's 404 between
// "nothing in flight" and "no such workload"; every caller here reaches this
// through Look, which already read the workload, and deployable, which already
// refused the states where it is gone. So the ambiguity is settled before the
// question is asked, and paying for it again would put a redundant round trip
// on the quiet path of every deploy.
//
// Only the second kind of error is wrapped. The refusal already names the
// workload, what is in flight and the remedy, so prefixing it would put
// "cannot tell whether" in front of a sentence that plainly knows. A
// replacement route that answered 500, or timed out, says nothing at all
// about the run it just stopped, and the reader is looking at a deploy rather
// than at a route.
//
// Kept apart from awaitReplaced: a swap can start between the plan and the
// apply, and only a check in front of the POST catches that one.
func guardRollout(workloadID, consequence string) error {
	err := guardReplacementFn(workloadID)
	if err == nil || errors.Is(err, workload.ErrReplacementInFlight) {
		return err
	}

	return fmt.Errorf("cannot tell whether workload %s already has a rollout in progress, so %s: %w",
		workloadID, consequence, err)
}

// lookSettled is the live read a plan is built from: the workload as it is,
// once it has stopped moving. A rollout is waited out first, then the
// workload's own status; both waits share one --poll-timeout.
func lookSettled(ctx context.Context, workloadID string, opts Options) (Live, error) {
	found, err := Look(workloadID)
	if err != nil {
		return Live{}, err
	}

	waitFrom := time.Now()

	replaced, previewed, err := awaitReplaced(ctx, found, opts)
	if err != nil {
		return replaced, err
	}

	// A preview that already said a deploy would wait says nothing further.
	if previewed {
		return replaced, nil
	}

	return awaitSteady(ctx, replaced, budgetLeft(opts, waitFrom))
}

// awaitReplaced waits out a swap somebody else started and re-reads the
// workload once it has landed. A dry run never waits; the bool reports that
// the preview already said a deploy would.
func awaitReplaced(ctx context.Context, live Live, opts Options) (Live, bool, error) {
	if !replaceable(live) {
		return live, false, nil
	}

	active, err := activeReplacementFn(live.WorkloadID)
	if err != nil {
		return live, false, fmt.Errorf(
			"cannot tell whether workload %s already has a rollout in progress, so nothing was deployed: %w",
			live.WorkloadID, err)
	}

	if active == nil {
		// Logged so a --debug transcript shows the route was asked at all.
		log.Debug("no rollout in flight; planning against the workload as read",
			"workload_id", live.WorkloadID)

		return live, false, nil
	}

	// A settled record lingers, so it is not waited on, but the workload is
	// re-read: the snapshot in hand may name the outgoing artifact.
	if workload.IsTerminalReplacementStatus(active.Status) {
		log.Debug("the rollout already settled; re-reading before planning",
			"workload_id", live.WorkloadID, "replacement_id", active.ID, "status", active.Status)

		refreshed, err := Look(live.WorkloadID)

		return refreshed, false, err
	}

	report := newReporter(opts.Stderr, opts.Spinner)

	report.say("  %s\n", tui.HintStyle.Render(replacingNote(live.WorkloadID, active)))

	if opts.DryRun {
		report.say("  %s\n", tui.HintStyle.Render(
			"A deploy would wait for this rollout to finish and plan against where it lands."))

		return previewedMidSwap(live), true, nil
	}

	if opts.Detach {
		// --detach is about the deploy; this wait comes before it.
		report.say("  %s\n", tui.HintStyle.Render(
			"Waiting for it to land before planning; --detach applies to the deploy."))
	}

	var settled held[workload.Replacement]

	const label = "Waiting for the rollout already in progress"

	err = report.wait(ctx, label,
		func(ctx context.Context, note tui.Noter) error {
			// Seeded with the record just read, so the wait can tell a rollout
			// that settled before the first poll from one that was never there.
			replacement, waitErr := waitReplacementFn(ctx, live.WorkloadID, active,
				opts.PollInterval, opts.PollTimeout, rolloutProgress(strings.ToLower(label), opts, report, note))
			settled.set(replacement)

			return waitErr
		})
	if err != nil {
		if failure := replacedFailed(live, settled.get(), err); failure != nil {
			return live, false, failure
		}

		report.say("  %s\n", tui.WarnStyle.Render(fmt.Sprintf(
			"⚠ That rollout ended as %s%s, so the workload is still on the version it was.",
			settled.get().Status, reasonClause(settled.get().Message))))
	}

	refreshed, err := Look(live.WorkloadID)

	return refreshed, false, err
}

// previewedMidSwap is the state a dry run plans against while a swap is in
// flight: running and stopped both read as settling, since the swap decides
// what differs. Errored keeps its verdict.
func previewedMidSwap(live Live) Live {
	live.SwapInFlight = true

	if live.State == StateRunning || live.State == StateStopped {
		live.State = StateSettling
	}

	return live
}

// replaceable says whether there is a workload for the replacement route to
// answer about: a missing or terminated one is not being replaced.
func replaceable(live Live) bool {
	if live.WorkloadID == "" {
		return false
	}

	switch live.State {
	case StateUnbound, StateMissing, StateTerminated:
		return false

	case StateStopped, StateSettling, StateRunning, StateErrored:
		return true

	default:
		return true
	}
}

// replacingNote says what is in flight, naming only the fields the platform
// filled in: a settings-only rollout carries no candidate artifact.
func replacingNote(workloadID string, active *workload.Replacement) string {
	note := "Workload " + workloadID + " is being replaced"

	if active.ArtifactID != "" {
		note += " onto artifact " + active.ArtifactID
	}

	if active.Status != "" {
		note += ", status " + active.Status
	}

	return note + "."
}

// replacedFailed is the verdict on a wait that did not come back clean: a
// failed rollout never promoted, so the run carries on; anything else is an
// error naming where the rollout got to.
func replacedFailed(live Live, settled *workload.Replacement, err error) error {
	if settled != nil && workload.IsFailedReplacementStatus(settled.Status) {
		return nil
	}

	where := "did not finish rolling out"
	if settled != nil && settled.Status != "" {
		where = "was still " + settled.Status
	}

	return fmt.Errorf(
		"the rollout of workload %s %s, so nothing was deployed; check 'dr workload status %s': %w",
		live.WorkloadID, where, live.WorkloadID, err)
}

// awaitSteady waits out a workload that is still moving, and hands back what
// it settled into.
//
// It runs before the plan rather than as a refusal after it, which is the whole
// change: a deploy arriving mid-transition is early rather than wrong, and
// telling someone to run the same command again in a minute is work the command
// can do itself. The state it waits for is a destination, not a healthy one, so
// a workload that settles into errored or stopped goes on to the paths that know
// what to do about those.
//
// It is the workload's own status that is waited on, which is narrower than it
// sounds: a workload being replaced reports itself running for the whole of the
// swap, so a rollout in flight is not something this can see. That case is
// caught by guardRollout instead, off the replacement route.
//
// The workload is re-read afterwards rather than patched with the status the
// wait ended on. The status is only half of what the plan is built from, and
// the other half is the spec: reading one from before the transition and one
// from after would compare a file against a snapshot that never existed.
//
// A dry run never waits, because blocking a preview for the poll timeout is the
// opposite of what a preview is for. What it must not do is pretend it knows
// the answer: the plan for a workload halfway through a transition depends on
// where the transition lands, so the state travels on unchanged and Render
// declines to call it up to date.
func awaitSteady(ctx context.Context, live Live, opts Options) (Live, error) {
	if live.State != StateSettling {
		return live, nil
	}

	report := newReporter(opts.Stderr, opts.Spinner)

	if opts.DryRun {
		report.say("  %s\n", tui.HintStyle.Render(
			"A deploy would wait for this to finish and plan against where it lands."))

		return live, nil
	}

	// Said before the wait, not after it. Without a terminal there is no
	// spinner and a phase prints nothing until it ends, so a CI log would
	// otherwise show no output at all for as long as the transition takes,
	// and the plan block that names the workload comes later still.
	report.say("  %s\n", tui.HintStyle.Render(fmt.Sprintf(
		"Workload %s is %s.", live.WorkloadID, live.Status)))

	if opts.Detach {
		// --detach is about not waiting for the deploy to serve. This wait is
		// before the deploy: what to apply cannot be known until the workload
		// stops moving. Saying so beats blocking in silence.
		report.say("  %s\n", tui.HintStyle.Render(
			"Waiting for it to settle before planning; --detach applies to the deploy."))
	}

	var settled held[workload.Workload]

	const label = "Waiting for the workload to settle"

	err := report.wait(ctx, label,
		func(ctx context.Context, note tui.Noter) error {
			wl, waitErr := waitSteadyFn(ctx, live.WorkloadID, opts.PollInterval, opts.PollTimeout,
				progress(strings.ToLower(label), opts, report, note))
			settled.set(wl)

			return waitErr
		})
	if err != nil {
		if failure := settleFailed(live, settled.get(), err); failure != nil {
			return live, failure
		}

		// The workload went away while this was waiting. That is drift, and
		// the read below is what says so.
	}

	return Look(live.WorkloadID)
}

// settleFailed explains a wait that did not land, and tells a workload that
// went away from one that is simply slow.
//
// A 404 is not a failure to settle. Look treats a workload the platform does
// not have as drift and lets the deploy recreate it, and a workload deleted
// while this was waiting deserves the same answer rather than a message
// pointing at an id that no longer exists. Returning nil hands the run back to
// the re-Look above, which reports StateMissing.
//
// Everything else names where the transition got to, which the wait returns
// precisely so a caller can say it: "still stopping after 30m" is what decides
// whether to wait longer or go and look at the platform, and the bare timeout
// says neither.
func settleFailed(live Live, settled *workload.Workload, err error) error {
	if isNotFound(err) {
		return nil
	}

	where := "did not finish settling"
	if settled != nil && settled.Status != "" {
		where = "was still " + settled.Status
	}

	return fmt.Errorf(
		"workload %s %s, so nothing was deployed; check 'dr workload status %s': %w",
		live.WorkloadID, where, live.WorkloadID, err)
}

// noteIgnoreFile passes on the note about a deprecated ignore filename.
// Sizing the working tree is the whole of what a --dry-run does, so this is
// the only point on that path where there is anything to say.
//
// Only the housekeeping note comes through here. The ignore-file problems that
// cost the user something are logged by the phase that finds them, so they
// survive a run that fails before reaching this line.
func noteIgnoreFile(code CodeChange, opts Options) {
	if code.IgnoreNotice == "" {
		return
	}

	fmt.Fprintf(opts.Stderr, "  %s\n", tui.HintStyle.Render(code.IgnoreNotice))
}

// bindLocked settles Locked for the one shape live state cannot answer: a
// manifest bound by artifact id, deploying to a workload that does not exist
// yet. Locked is otherwise read off the artifact the workload is running, and
// a create has no workload to read it from, so the result would say draft
// about an artifact that may well be permanent.
//
// That is not a cosmetic slip. Deploying a locked, versioned artifact onto a
// fresh workload is how a promotion works, and getting it wrong there tells
// someone their permanent deploy is temporary and then advises promoting it,
// which the platform answers with a 422 because the artifact is already
// locked. The reader is left with a warning they cannot act on.
//
// Only creates ask. A roll onto a live workload cannot hit this, because the
// platform refuses to swap a draft for a locked version and the run fails on
// its own terms long before anything is printed.
//
// A failure to read is returned rather than shrugged off. The id came from
// the file, so an artifact that cannot be read is one the deploy was going to
// fail on anyway, and saying so here costs a create instead of a plan that
// was never true.
func bindLocked(loaded Loaded, plan Plan, result *Result) error {
	if !plan.Creates || result.Locked {
		return nil
	}

	bound := loaded.Compiled.ArtifactID
	if bound == "" {
		return nil
	}

	locked, err := lockedAlready(bound)
	if err != nil {
		return err
	}

	result.Locked = locked

	return nil
}

// noteUnusedForce reports a --force-build that is about to do nothing,
// because a run which stops without saying so reads as a rebuild that quietly
// happened. A dry run is excluded: it changes nothing by definition, and the
// flag not having been used is the least of what it did not do.
//
// The flag is idle in one case only now that the plan carries it: a manifest
// whose image the platform does not build. The deploy goes ahead and may well
// succeed, so nothing invites a second look at the image it is serving. On a
// built project the flag always deploys.
func noteUnusedForce(plan Plan, opts Options) {
	if !opts.ForceBuild || opts.DryRun || plan.Code.Applies {
		return
	}

	fmt.Fprintf(opts.Stderr,
		"  --force-build had no effect: this manifest does not build its image, so there is nothing to rebuild.\n")
}

// load finds the manifest, running the setup wizard when there is none: the
// screens on a terminal, the same answers taken from the project without
// one. Either way the file is written before the deploy reads it, so the
// choices the run made are on disk to read and to commit.
//
// A missing manifest used to be an error without a terminal, on the rule
// that this command never deploys by guessing. The refusal was never
// preventing a guess — `dr workload config --yes` makes the identical one,
// from ./Dockerfile and its EXPOSE — it only required that the guess be made
// by the other command, and the cost was a dead end: the error named a
// command whose own help says it opens a wizard, so an agent asked for a
// human and stopped. What keeps the rule honest is the
// committed file, which is as true here as it is there, and the report below
// that says the file was written: nobody commits a file they were not told
// about, and a CI job that never commits it would create a workload per run.
func load(opts Options) (Loaded, error) {
	t := opts.Target

	loaded, err := Load(t)
	if err == nil {
		if opts.SpecFile != "" {
			return loaded, fmt.Errorf("--spec-file is for a first deploy, and this project already has %s; "+
				"edit that file, or delete it to start over", manifest.FileNameFor(t.Env))
		}

		// A --use-case-id that disagrees with the file is refused before
		// --sync-env re-sends a secret. Run applies the flag afterwards, on
		// whichever file the run ends up reading.
		if _, _, err := withUseCase(loaded, opts.UseCaseID); err != nil {
			return loaded, err
		}

		loaded, err = opts.resolveMissing(loaded)
		if err != nil {
			return loaded, err
		}

		// What --sync-env reports has to name the file the answer picked.
		opts.Target = loaded.Target

		return opts.editEnv(loaded)
	}

	if !errors.Is(err, ErrNoManifest) {
		return loaded, err
	}

	// A named environment is never created by a deploy: the file holds its own
	// workload binding, and a guess copied from the default would be wrong.
	if t.Env != "" {
		return loaded, fmt.Errorf("no %s in %s or any parent directory. Create it with "+
			"'dr workload config --env %s [--copy-from <env|file>]%s'",
			manifest.FileNameFor(t.Env), t.Dir, t.Env, manifest.DirFlag(t.Dir))
	}

	// Remedy for the same reason the deploy path sets it: nothing setup prints
	// today names a flag, but the fallback is `dr workload config`, and a
	// default that is wrong for this caller is one nobody will notice going
	// wrong.
	//
	// DryRun travels: a preview must not write the file it is previewing, and
	// the wizard already knows how to render one without writing it. The plan
	// is then computed from those bytes, so a dry run on a fresh project shows
	// the file a real run would write and what it would do next, which is the
	// natural first move for anyone looking before they deploy.
	//
	// A project the wizard cannot read still refuses, in its own words: with
	// no Dockerfile it cannot infer an image source and says which flags
	// settle it. That error is better than one written here, because it is
	// the one `dr workload config` gives for the same project.
	setup, err := runWizardFn(wizard.Options{
		Target:         t,
		NonInteractive: opts.NonInteractive,
		DryRun:         opts.DryRun,
		Remedy:         "dr workload up" + manifest.DirFlag(t.Dir),
		Stderr:         opts.Stderr,
		SpecFile:       opts.SpecFile,
	})
	if err != nil {
		return Loaded{}, setupRefused(err, opts.NonInteractive, t.Dir)
	}

	reportSetup(setup, opts)

	if opts.DryRun {
		return LoadRendered(setup.Content, setup.Path)
	}

	// The wizard's directory question may have moved the project, and the
	// deploy has to follow the file it wrote: re-searching from where the
	// command ran walks upward and cannot see a manifest one level down.
	if setup.Path != "" {
		return Load(wapi.Target{Dir: filepath.Dir(setup.Path), Env: t.Env})
	}

	return Load(t)
}

// reportSetup says what setup just did to the project, because nothing else
// in this run will: the deploy reports the workload, and the file it read on
// the way is not part of that story.
//
// The path is always named, since the file has to be committed for the next
// deploy to find the workload this one creates. The contents are printed only
// when nobody saw them: a headless run answered every question itself, and
// this is the one place its answers are shown; on a terminal the person just
// walked through the screens. A dry run prints them either way, because the
// file is the whole of what it is previewing. Literals get the same warning
// `dr workload config` gives, for the same file.
func reportSetup(setup wizard.Result, opts Options) {
	if opts.Stderr == nil {
		return
	}

	short := wizard.ShortPath(setup.Path)

	// The plan that follows opens with a blank line of its own.
	switch {
	case opts.DryRun:
		fmt.Fprintf(opts.Stderr, "Dry run: %s was not written. A real run writes it first, then deploys:\n\n%s",
			short, setup.Content)

		return
	case opts.NonInteractive:
		fmt.Fprintf(opts.Stderr, "✓ Wrote %s from the project; commit it, every later deploy reads it.\n\n%s",
			short, setup.Content)
	default:
		fmt.Fprintf(opts.Stderr, "✓ Wrote %s; commit it, every later deploy reads it.\n", short)
	}

	wizard.WarnLiterals(opts.Stderr, setup.Draft.EnvVars)
}

// setupRefused says which command the flags in a headless setup failure
// belong to.
//
// The wizard's own message names them — "--build-mode image with --image", and
// the rest — but it is the same message whether `dr workload config` or this
// deploy ran it, and those flags exist only on the first. Left alone, a reader
// told to pass --image to a command that has no such flag learns that the hard
// way. An interactive run is left untouched: nobody there was given flags to
// be confused about.
func setupRefused(err error, nonInteractive bool, dir string) error {
	// A spec file with no workload name already names the command that takes
	// --name; the suffix would send the reader to one without the file.
	if !nonInteractive || errors.Is(err, wizard.ErrSpecFileUnnamed) {
		return err
	}

	return fmt.Errorf("%w. Pass them to 'dr workload config%s', then run this again", err, manifest.DirFlag(dir))
}

// editEnv applies the .env re-entry this run asked for, against the manifest
// this deploy is about, and re-reads the file when the edit moved it. Asked
// for nothing, it reports what the two files disagree about and changes
// neither.
//
// It runs before the plan rather than after, so what reaches the platform is
// the file as edited: an import that landed and a deploy that did not carry it
// would leave the variable in the manifest, absent from the container, and
// nothing to say which of the two runs was wrong.
//
// The wizard is given the manifest's own directory rather than this command's,
// because `up` searches upward for the file and the edit has to land on the one
// being deployed, next to the .env that pairs with it.
//
// The notice is the whole of what a bare deploy does with .env, and it keeps
// the rule the flags were built around rather than bending it: a deploy stays
// a function of the committed repo, and reading the file to say the two have
// parted is not deploying from it. The alternative was the silence this
// replaces, where a run whose .env had just been edited answered "Already up
// to date", which is a claim about being in sync made without looking at the
// file the reader had in front of them. `dr workload config` had the notice
// all along, and nothing on the deploy path pointed at it.
func (o Options) editEnv(loaded Loaded) (Loaded, error) {
	// What a notice tells the reader to run, carrying this run's --dir.
	// `config` looks only in the directory it is given while `up` walks upward
	// for the manifest, so a bare flag on a deploy made from a subdirectory
	// would name a command that cannot find the file the notice is about.
	remedy := "dr workload up" + dirFlagFor(loaded)

	if !o.SyncEnv {
		o.reportEnvDrift(loaded.Target, remedy, loaded.Manifest)

		return loaded, nil
	}

	// A dry run previews the edit and writes nothing, which is the only way
	// `up --dry-run` can keep its promise: an import that minted a credential
	// and rewrote the manifest would have changed two things the plan below
	// then reports it is not going to do.
	edit, err := runWizardFn(wizard.Options{
		Target:         loaded.Target,
		NonInteractive: true,
		DryRun:         o.DryRun,
		SyncEnv:        true,
		Confirm:        o.ConfirmEnv,
		ConfirmDelete:  o.ConfirmDelete,
		ConfirmReuse:   o.ConfirmReuse,
		Remedy:         remedy,
		Stderr:         o.Stderr,
	})
	if err != nil {
		return Loaded{}, err
	}

	// Only a real write moves the file the plan reads. A dry run reports
	// planned and leaves the manifest where it was, so the deploy below plans
	// from what is on disk, which is what a dry run is for.
	o.reportEnvEdit(edit)

	if edit.Action != wizard.ActionUpdated {
		return withEnvEdit(loaded, edit), nil
	}

	// The file the plan is about to be computed from is not the one already
	// read, so it is read again rather than patched in memory: the deploy
	// validates and compiles what is on disk, and that is what a later run
	// will compare against.
	reloaded, err := Load(loaded.Target)
	if err != nil {
		return Loaded{}, err
	}

	return withEnvEdit(reloaded, edit), nil
}

// reportEnvDrift puts the drift notice on the deploy's own margin and
// separates it from the plan below.
//
// Only the notice is moved. The wizard's status lines, the ones that report
// what an import or a rotation did, already carry the deploy's two spaces
// because they were written to sit beside its own; wrapping those as well
// would put them at four while `up`'s own summary of the same edit stayed at
// two. Its prose is the half that starts flush.
func (o Options) reportEnvDrift(t wapi.Target, remedy string, parsed *manifest.Manifest) {
	if o.Stderr == nil {
		return
	}

	// No separator after it. The plan supplies its own leading newline when it
	// has no header to print and none when it has, so a blank line added here
	// would be doubled on a create; and every other preamble this command
	// prints, the ignore notice and the summary of an env edit, already sits
	// straight above the plan. Whether the plan should lead with a blank line
	// of its own is a question about all of them.
	wizard.ReportEnvDrift(t, remedy, indent(o.Stderr, deployMargin), parsed)
}

// reportEnvEdit says what the flags did to the manifest, before the plan that
// was computed from the result of it.
//
// The wizard has already reported what it sent to the credential store, which
// is the half that happens off this machine. What is left is the half that
// happened to the file, and on a dry run the fact that the plan below knows
// nothing about it: nothing was written, so the plan describes the manifest as
// it stands rather than as the flags would leave it.
func (o Options) reportEnvEdit(edit wizard.Result) {
	if o.Stderr == nil {
		return
	}

	var parts []string

	if edit.EnvKeysListed > 0 {
		parts = append(parts, fmt.Sprintf("%d %s added from %s",
			edit.EnvKeysListed, wizard.Plural(edit.EnvKeysListed, "variable", "variables"), wizard.EnvFileName))
	}

	if edit.EnvValuesUpdated > 0 {
		parts = append(parts, fmt.Sprintf("%d declared %s updated to match %s",
			edit.EnvValuesUpdated, wizard.Plural(edit.EnvValuesUpdated, "value", "values"), wizard.EnvFileName))
	}

	// Said out loud, and last, because it is the one act that loses
	// configuration rather than gaining it. A run that added three variables
	// and dropped four would otherwise report only the three.
	if edit.EnvNamesRemoved > 0 {
		parts = append(parts, fmt.Sprintf("%d %s removed, gone from %s",
			edit.EnvNamesRemoved, wizard.Plural(edit.EnvNamesRemoved, "variable", "variables"), wizard.EnvFileName))
	}

	if len(parts) == 0 {
		return
	}

	if o.DryRun {
		fmt.Fprintf(o.Stderr, "  %s would have %s. The plan below is for %s as it stands.\n",
			tui.HintStyle.Render("~"), strings.Join(parts, ", "), manifest.FileNameFor(o.Target.Env))
	} else {
		fmt.Fprintf(o.Stderr, "  %s %s: %s.\n",
			tui.SuccessStyle.Render("✓"), manifest.FileNameFor(o.Target.Env), strings.Join(parts, ", "))
	}

	// The same disclosure `dr workload config` owes for the same act. These
	// flags put values into a file headed for git, and which command carried
	// them there does not change who needs to read the names before it is
	// committed.
	wizard.WarnLiterals(o.Stderr, edit.Draft.EnvVars)
}

// withEnvEdit carries the wizard's counts onto the load, so the run can report
// an edit the plan has no way to show.
func withEnvEdit(loaded Loaded, edit wizard.Result) Loaded {
	loaded.Env = EnvEdit{
		KeysAdded:      edit.EnvKeysListed,
		ValuesUpdated:  edit.EnvValuesUpdated,
		NamesRemoved:   edit.EnvNamesRemoved,
		SecretsRotated: edit.EnvSecretsRotated,
		SecretsFailed:  edit.EnvSecretsNotRotated,
		SecretsPending: edit.EnvSecretsPending,
		Literals:       wizard.LiteralNames(edit.Draft.EnvVars),
	}

	return loaded
}

// boundID is the workload this run is about, for the envelope and for a
// failure that has to report something.
//
// A binding that resolved to nothing is deliberately not it. Nothing answers
// to that id, so handing it to a caller gives them something whose only use is
// a 404, and a run that then fails to create would have reported a workload
// that has never existed. The create overwrites this on success; the plan
// carries the dead id separately, for a reader rather than for a script.
//
// Keyed on the state rather than on plan.PriorWorkloadID, which today tracks
// the same thing. Deciding what the envelope reports by testing a render field
// welds the two together across files: the moment anything populates that
// field for a second state, this empties WorkloadID, reportable() goes false,
// and the whole JSON document disappears from stdout on a failed run.
func boundID(live Live) string {
	if live.State == StateMissing {
		return ""
	}

	return live.WorkloadID
}

// dirFlagFor is the " --dir <path>" a remedy has to carry to reach this
// project, followed by " --env <name>" for a named environment, and empty when
// the working directory and the default environment already do.
//
// A message that names `dr workload delete <id>` without it is false in
// exactly the layout --dir was added for: a project one level down is
// invisible to a search that only walks upward, so the command runs, finds
// nothing, and prints nothing. `delete` prints the same suffix back at `up`,
// so both go through one implementation rather than two notions of "already
// there" that can disagree about one directory.
func dirFlagFor(loaded Loaded) string {
	return manifest.DirFlag(loaded.Target.Dir) + manifest.EnvFlag(loaded.Target.Env)
}

// name is what to call this workload: the live one's name once it exists, the
// file's before that.
func name(loaded Loaded, live Live) string {
	if live.Name != "" {
		return live.Name
	}

	return loaded.Manifest.Name()
}

// apply carries out the plan, or explains why it cannot.
//
// Most of the explaining happens earlier: Run refuses the states a deploy
// cannot land on before it prints the plan, so a refusal no longer announces
// work it will not attempt. deployable stays here as the backstop it always
// was, and is the only thing that answers for a workload which was steady when
// it was read and is moving again by the time it is acted on.
func apply(ctx context.Context, loaded Loaded, live Live, plan Plan, result Result, opts Options) (Result, error) {
	if err := deployable(live, plan, result.Name, dirFlagFor(loaded)); err != nil {
		return result, err
	}

	report := newReporter(opts.Stderr, opts.Spinner)

	lock, err := prepare(loaded, live, plan, &result, opts, report)
	if err != nil {
		return result, err
	}

	// A stopped workload is started before anything else. Everything below
	// changes a workload that has to be running to receive it: a rollout
	// promotes onto something serving, and a settings change is followed by a
	// wait for the workload to come back.
	//
	// This used to refuse whenever the file asked for more than a start, on the
	// grounds that coming up on the version it was stopped on and then failing
	// was the worst of both. It is not: the user asked for the workload to be
	// up, so a failed roll that leaves it up on the old version is exactly what
	// a failed roll against a running workload leaves behind, while the refusal
	// left it switched off and told the reader to run two more commands.
	//
	// Starting first is also what keeps this one deploy rather than two. From
	// the line below, a run against a stopped workload is indistinguishable
	// from a run against a running one. live is deliberately not rewritten to
	// say so: nothing below reads its state or status, and the fields that are
	// read describe the artifact rather than the workload, so faking a refresh
	// would advertise a consistency this value does not have.
	if live.State == StateStopped {
		result, err = startFirst(ctx, live, plan, result, opts, report)
		if err != nil || plan.OnlyStarts() {
			return result, err
		}

		plan = afterStart(plan, result, report)
	}

	// A runtime-only change is applied to the workload in place, with no new
	// version minted. Asked through the plan rather than restated here, so the
	// branch and the credential skip that mirrors it cannot drift apart: they
	// are the same question, and answering it twice is how a roll comes to skip
	// a check or a resize comes to fail one.
	if plan.Retunes() {
		return retune(ctx, loaded, result, opts, report)
	}

	// A workload that already exists is replaced rather than created: the
	// endpoint has to survive, and something is serving on it meanwhile.
	if plan.RollsArtifact() {
		return roll(ctx, loaded, live, plan, lock, result, opts, report)
	}

	// A published image is one POST. Anything the platform builds has to be
	// given somewhere to put the code and time to turn it into an image
	// first, which is a different shape of deploy rather than a longer one.
	if plan.Code.Applies {
		return buildAndCreate(ctx, loaded, plan.Code, result, opts, report)
	}

	return create(ctx, loaded, loaded.Compiled.Payload, result, opts, report)
}

// prepare is what an apply does before it starts, rolls or resizes anything.
//
// The seed is pulled first, so a directory that turns out to hold the wrong
// thing is refused before the run has touched the workload. Then everything
// that can refuse this run, because a start is a mutation and the apply
// performs one. The Use Case link comes last of the three and before the
// rest: the platform checks a rollout against the workload's links. A link it
// makes is recorded on result at once, so a run that fails later says so.
func prepare(loaded Loaded, live Live, plan Plan, result *Result, opts Options, report *reporter) (bool, error) {
	if err := seedIfMinting(loaded, live, plan, opts); err != nil {
		return false, err
	}

	lock, err := beforeAnything(loaded, live, plan, *result, opts)
	if err != nil {
		return false, err
	}

	result.UseCaseLinked, err = link(plan, live.WorkloadID, report)

	return lock, err
}

// linkOnly is the whole of a run whose only change is the Use Case link: a
// link is no reason to start, build or roll anything. --promote still locks
// what is serving, as it does on a run with nothing to do, and every check
// on that lock runs before the link is made, so a lock it would refuse
// changes nothing.
func linkOnly(loaded Loaded, live Live, plan Plan, result Result, opts Options) (Result, error) {
	if err := deployable(live, plan, result.Name, dirFlagFor(loaded)); err != nil {
		return result, err
	}

	locks := opts.Lock && !result.Locked
	if locks {
		if err := lockGuards(loaded, live, result); err != nil {
			return result, err
		}
	}

	report := newReporter(opts.Stderr, opts.Spinner)

	sent, err := link(plan, live.WorkloadID, report)
	result.UseCaseLinked = sent

	if err != nil {
		return result, err
	}

	result.Action = ActionLinked

	if !locks {
		return result, nil
	}

	return lock(result, report)
}

// beforeAnything runs every check that can still refuse, and settles the one
// question that needs a person, so that nothing below can turn the run away
// after it has already changed something. It reports whether the version this
// run rolls has to be locked.
//
// The ordering matters now in a way it did not before. A stopped workload with
// drift used to be refused outright, so the credential check, the in-flight
// rollout guard and the locked-production confirm all sat comfortably after it.
// Now the run starts the workload first, and a refusal that came later would
// leave production switched on and serving traffic it was deliberately stopped
// from serving, under a message saying nothing had changed.
func beforeAnything(loaded Loaded, live Live, plan Plan, result Result, opts Options) (bool, error) {
	// The only check here that needs the network for the file's own sake: a
	// credential id is the one thing the local ledger cannot judge. It runs
	// once rather than per branch: a stopped workload with drift now reaches
	// both the start and the roll, each of which used to verify for itself,
	// and the check is a round trip per reference.
	if err := verifyCredentials(credentialRefs(loaded, plan), result.Name, manifest.FileNameFor(loaded.Target.Env)); err != nil {
		return false, err
	}

	if !plan.RollsArtifact() && len(plan.Runtime) == 0 {
		return false, nil
	}

	// A swap already in flight is about to move the workload somewhere this run
	// has not planned for. roll and retune each guard immediately before their
	// own call, which is the check that actually holds and which covers a
	// workload that is already up; this one exists for the workload that is
	// not, so a doomed run does not start something it is then going to refuse
	// to deploy onto.
	if live.State == StateStopped {
		if err := guardRollout(live.WorkloadID, "the workload was left stopped"); err != nil {
			return false, err
		}
	}

	if !plan.RollsArtifact() {
		return false, nil
	}

	// Asked before the first mutation rather than after the candidate is
	// minted. Agreeing still costs nothing that cannot be undone, since the
	// lock itself is taken immediately before the swap; declining now costs
	// neither a draft nor a workload switched on to be rolled off again.
	return confirmLock(live, result.Name, opts)
}

// credentialRefs is what this run has to verify before it mutates anything,
// and nothing at all for a change that only moves the sizing of something
// already running.
//
// That exception is the deliberate one: a runtime-only change sends no
// environment at all, so the artifact keeps every variable it already has and a
// credential this deploy does not touch must not be able to refuse a resize.
//
// A stopped workload is not covered by it, even when sizing is all its file
// moved, because the run starts the workload as well. A start is when the
// container resolves its references, so a credential deleted while the workload
// was off would otherwise surface minutes later as a container that will not
// come up. Every remaining run either builds a version out of the references or
// starts a container that reads them, so it verifies.
func credentialRefs(loaded Loaded, plan Plan) []manifest.CredentialRef {
	if plan.SendsNoEnvironment() {
		return nil
	}

	return loaded.Compiled.CredentialRefs
}

// previewCredentials is the credential check a real run makes, asked of a dry
// run so that the preview and the deploy agree about the file. A plan whose
// only change is the Use Case link is exempt, as it is when applied.
//
// A placeholder is not asked about. The setup wizard and --sync-env write it
// where a real run stores the credential and puts its id, and a dry run stores
// nothing, so judging it would refuse the preview of a file that deploys. A
// placeholder left in the file by hand still stops a real run, and a dry run
// does not say so.
func previewCredentials(loaded Loaded, plan Plan, workloadName string) error {
	if plan.Action() == ActionLinked {
		return nil
	}

	var concrete []manifest.CredentialRef

	for _, ref := range credentialRefs(loaded, plan) {
		if ref.CredentialID != manifest.CredentialPlaceholder {
			concrete = append(concrete, ref)
		}
	}

	return verifyCredentials(concrete, workloadName, manifest.FileNameFor(loaded.Target.Env))
}

// announce prints the plan and says whether the run may carry it out, which is
// one act rather than two: whether the plan is going to be applied changes how
// it has to be written, so the question is asked before anything is printed.
//
// A refusal and a stderr that will not take a write are returned the same way,
// because Run answers both identically: the result so far, and the error.
//
// Only a plan with something in it is judged. An empty plan says what it found
// rather than listing work, so there is no announcement to correct, and
// refusing here would turn today's exit 0 into a failure for a run that was
// never going to change anything. --promote is the one empty plan that still
// mutates, and lockOnly asks the same question for itself.
func announce(loaded Loaded, live Live, plan Plan, result Result, opts Options) error {
	var refused error

	if !plan.Empty() {
		refused = refusal(loaded, live, plan, result.Name, opts.DryRun)

		if refused == nil && opts.DryRun {
			refused = previewCredentials(loaded, plan, result.Name)
		}
	}

	summary := Summary{
		Name:       result.Name,
		WorkloadID: result.WorkloadID,
		Status:     live.Status,
		Refused:    refused != nil,
		// Carried through announce rather than read by the renderer, because
		// it is what this run already did to the credential store and the plan
		// is what it is about to do to the workload. The verdict needs both:
		// an empty plan is the truth about the manifest and not about the
		// value the workload goes on serving until it is restarted.
		SecretsRotated: result.Env.SecretsRotated,
	}

	if err := rendererFor(opts.Diff)(opts.Stderr, summary, plan); err != nil {
		return err
	}

	return refused
}

// refusal is why the state this plan was built against cannot take it, and nil
// when it can.
//
// It is asked before the plan is printed. `up`'s contract is that the plan is
// what is about to happen, so a block of changes above a refusal announces work
// that is not going to be attempted, and the reader only finds that out on the
// last line.
//
// Settling is exempt on a dry run alone, which is the one asymmetry here.
//
// A moving workload is waited out before the plan is built, so a dry run is
// what ordinarily reaches a plan still settling: it does not wait, and it has
// nothing to refuse, because it previews where the deploy would land rather
// than acting on where the workload is. Refusing it would contradict the line
// printed directly above the plan, which says a deploy would wait.
//
// A real run reaching here settling is a different thing entirely. awaitSteady
// ends with a fresh Look, so the workload was steady when the wait landed and
// is moving again one call later. That run is not previewing anything, and
// deployable refuses it moments afterwards regardless -- so leaving it out of
// the question here bought nothing and cost the plan its disclaimer, which is
// the whole defect this change exists to fix, in the one state the report named
// alongside errored. deployable keeps its settling branch as the backstop for
// everything that reaches the apply by another route.
func refusal(loaded Loaded, live Live, plan Plan, workloadName string, dryRun bool) error {
	// A project the platform cannot build from is refused whatever the
	// workload is doing: where a swap lands does not change the files.
	if plan.Unbuildable != "" {
		return fmt.Errorf(
			"nothing was deployed: %s. Fix the project, or run 'dr workload config%s' to pick another build, then deploy again",
			plan.Unbuildable, dirFlagFor(loaded))
	}

	// A terminated workload has to be deleted whatever the file names, and
	// after that the run is a create, which this swap check does not apply
	// to. Saying so first saves a round trip through repointing artifactId.
	if live.State == StateTerminated {
		return deployable(live, plan, workloadName, dirFlagFor(loaded))
	}

	if plan.Incompatible != "" {
		return fmt.Errorf("nothing was deployed: %s, then deploy again", plan.Incompatible)
	}

	// A preview of a moving workload reports the state and refuses nothing:
	// the deploy would wait and plan against where the swap lands.
	if dryRun && (live.State == StateSettling || live.SwapInFlight) {
		return nil
	}

	return deployable(live, plan, workloadName, dirFlagFor(loaded))
}

// deployable refuses the live states that cannot take this deploy, one
// message each. None is a guess: an unsettled workload may still be on its
// way somewhere, a terminated one is not coming back, and an errored one has
// nothing safe underneath it, which only matters to a deploy that would leave
// what it is running in place.
//
// Missing is not among them. A binding that resolves to nothing is drift, and
// the apply for it is a create; the plan says which id went missing so a
// wrong-instance run is visible rather than silent.
//
// Terminated is, even though it too names something that will never run again.
// The difference is that it still exists: it holds its name and its artifact,
// so a create collides with itself, and the message has to name the one thing
// that clears the way rather than pretend the workload is gone.
//
// Stopped is not among them either. A stopped workload is one POST away from
// being deployable, and `up` means "make the file true", which for something
// that is not running means starting it, and then applying whatever else the
// file asks for onto the workload that is now up.
//
// Errored is refused only for a plan that replaces nothing: a roll or a resize
// is the recovery, with no serving generation for the swap to endanger, while
// a run with nothing new to deploy could only put the same failure back. A
// plan whose only change is the Use Case link is let through as well: the link
// touches nothing the workload runs, so there is no failure for it to repeat.
func deployable(live Live, plan Plan, workloadName, dirFlag string) error {
	switch live.State {
	case StateTerminated:
		return fmt.Errorf(
			"workload %s is terminated, which cannot be undone, and it still holds its name and artifact — "+
				"%s, then deploy again. %s",
			workloadName, deleteRemedy(live.WorkloadID, dirFlag, plan.manifestFile()), recreateNote)

	case StateErrored:
		if plan.Replaces() || plan.Action() == ActionLinked {
			return nil
		}

		return erroredRefusal(live, plan, workloadName, dirFlag)

	case StateSettling:
		// The backstop, not the answer. Every run waits a moving workload out
		// before the plan is built, so what reaches here is a workload that was
		// steady when it was read and is moving again by the time it is acted
		// on. The message describes rather than explains: this has no way to
		// know which of the two reads was the stale one.
		return fmt.Errorf(
			"workload %s is %s, which is not a state a deploy can act on. "+
				"Check 'dr workload status %s', then deploy",
			workloadName, live.Status, live.WorkloadID)

	case StateUnbound, StateMissing, StateRunning:
		return nil

	case StateStopped:
		return startable(live, workloadName)

	default:
		return nil
	}
}

// erroredRefusal is the errored workload with nothing new to roll onto it.
// Deploying the same thing again could only reproduce the failure, so the run
// stops and names what would not: --force-build for an image the platform
// builds, since the registry losing it is what the flag is for, a change to
// the image or artifact otherwise, and the delete as the last resort it was.
func erroredRefusal(live Live, plan Plan, workloadName, dirFlag string) error {
	return fmt.Errorf(
		"workload %s is errored%s, and nothing here would change what it runs. "+
			"%s%s. If it stays errored, %s, then deploy again. %s",
		workloadName, reasonClause(plan.Reason), erroredCaveat(live.WorkloadID),
		erroredRemedy(plan, dirFlag), deleteRemedy(live.WorkloadID, dirFlag, plan.manifestFile()), recreateNote)
}

// erroredRemedy is what would give the errored workload something new to run.
func erroredRemedy(plan Plan, dirFlag string) string {
	if plan.Code.Applies {
		return fmt.Sprintf(
			"Run 'dr workload up --force-build%s' to build the image again and roll a new version onto it, "+
				"which is the fix when the registry no longer has the image it was built into; "+
				"for anything else, change the code or %s and deploy again",
			dirFlag, plan.manifestFile())
	}

	return fmt.Sprintf(
		"This manifest does not build its image, so change the image or the artifact %s names and deploy again",
		plan.manifestFile())
}

// reasonClause is the platform's reason in parentheses, ready to follow the
// word "errored", and empty when there is none to add.
func reasonClause(reason string) string {
	if reason == "" {
		return ""
	}

	return " (" + reason + ")"
}

// startable refuses the one status that cannot be started. The platform
// no-ops a start of a suspended workload, so accepting it would poll until
// the timeout for a transition that is never coming. Interrupted can be
// started.
func startable(live Live, workloadName string) error {
	if !workload.IsSuspendedWorkloadStatus(live.Status) {
		return nil
	}

	return fmt.Errorf(
		"workload %s is suspended, which a deploy cannot undo: the platform ignores a start while it is "+
			"in that state. Find out why it was suspended before deploying again",
		workloadName)
}

// create makes the workload and waits for it to serve. payload is the create
// request: the compiled manifest as it stands for a published image, or the
// same thing with the inline artifact swapped for the id of the one that was
// just built.
//
// The binding is written back the moment the workload exists, before anything
// else can fail, so a run that dies during the wait still leaves the next one
// able to find what it made.
func create(
	ctx context.Context,
	loaded Loaded,
	payload json.RawMessage,
	result Result,
	opts Options,
	report *reporter,
) (Result, error) {
	var created *workload.Workload

	err := report.run("Creating workload", func() error {
		wl, createErr := createWorkloadFn(payload)
		if createErr != nil {
			return enclaveRefusal(nameTaken(createErr, result.Name, loaded.Path, dirFlagFor(loaded)), loaded.manifestFile())
		}

		created = wl

		return nil
	})
	if err != nil {
		return result, err
	}

	result.WorkloadID = created.ID
	result.ArtifactID = created.ArtifactID
	result.Endpoint = created.Endpoint
	result.Status = created.Status
	result.Action = ActionCreated

	if err := writeWorkloadIDFn(loaded.Path, created.ID); err != nil {
		return result, fmt.Errorf(
			"workload %s was created but its id could not be written to %s. "+
				"Set 'workloadId: %s' by hand, replacing any workloadId already there, "+
				"or the next deploy will create a second workload: %w",
			created.ID, loaded.Path, created.ID, err)
	}

	if opts.Detach {
		report.say("  Workload %s requested; not waiting.\n", created.ID)

		return result, nil
	}

	return settle(ctx, created.ID, workload.Serving{}, result, opts, report)
}

// startFirst brings a stopped workload up so the rest of the plan has
// something to land on, and is the whole apply when starting is all the plan
// asks for.
//
// Nothing is written back and nothing is compiled here, because nothing is
// being changed. The workload keeps the artifact it was stopped on, which is
// either the version this run just confirmed the file still describes, or the
// one the roll below is about to replace.
//
// --detach is honoured only for a start that is the whole run. When more
// follows, the wait is a prerequisite rather than the deploy: the rollout
// cannot be requested against a workload that is not up yet, and it is the
// rollout that --detach returns without waiting for. Saying so is better than
// silently blocking, so the note goes out before the wait rather than after it.
func startFirst(ctx context.Context, live Live, plan Plan, result Result, opts Options, report *reporter) (Result, error) {
	if err := requestStart(result.WorkloadID, report); err != nil {
		return result, err
	}

	result.Action = ActionStarted

	only := plan.OnlyStarts()

	if opts.Detach && only {
		// Without this the envelope reports "stopped" beside an action of
		// "started", which reads as a run that did nothing.
		result.Status = startingStatus(live.Status)

		report.say("  Workload %s start requested; not waiting.\n", result.WorkloadID)

		return result, nil
	}

	if opts.Detach {
		report.say("  Waiting for the start before deploying onto it; --detach applies to the deploy.\n")
	}

	// Only the run that ends here may lock: locking is about the artifact left
	// serving, and a start that is about to be rolled off is not that.
	if only {
		return settle(ctx, result.WorkloadID, workload.Serving{}, result, opts, report)
	}

	result, err := awaitRunning(ctx, result.WorkloadID, workload.Serving{}, result, opts, report)
	if err != nil && workload.IsErroredWorkloadStatus(result.Status) {
		// The start is a prerequisite rather than the deploy, and what follows
		// replaces the generation that just failed. Failing here closed a loop:
		// a stopped workload whose image is gone cannot be started, so a deploy
		// that insisted on starting it first never reached the rebuild.
		report.say("  Workload %s came up errored; the deploy goes on, since what follows replaces what it is running.\n",
			result.WorkloadID)

		return result, nil
	}

	return result, err
}

// afterStart is the plan with the one answer in it that the start can change.
//
// Everything else was decided about the file and the artifact, which a start
// does not touch. Inheriting the image is the exception: inheritsImage read a
// stopped workload's image as trustworthy because nothing had said otherwise,
// and a start that came up errored is the thing that says otherwise. It is the
// same evidence on which an already-errored workload never inherits. Left
// standing, the copy would carry the image that just failed onto the version
// this run promotes, and under --promote lock it there for good, leaving a
// permanently locked artifact pointing at an image that does not work.
func afterStart(plan Plan, result Result, report *reporter) Plan {
	if !plan.InheritsImage || !workload.IsErroredWorkloadStatus(result.Status) {
		return plan
	}

	plan.InheritsImage = false
	plan.InPlace = false

	report.say("  The image it failed to come up on cannot be trusted, " +
		"so the new version is built rather than copied.\n")

	return plan
}

// requestStart POSTs the start and passes on the one thing the platform says
// about it.
func requestStart(workloadID string, report *reporter) error {
	var ack *workload.WorkloadOperationResponse

	err := report.run("Starting workload", func() error {
		response, startErr := startWorkloadFn(workloadID)
		ack = response

		return startErr
	})
	if err != nil {
		return fmt.Errorf("cannot start workload %s: %w", workloadID, err)
	}

	// The only place the platform says it did nothing: a start it no-ops comes
	// back 200 with a message saying so.
	if ack != nil && ack.Status != "" {
		report.say("  %s\n", ack.Status)
	}

	return nil
}

// startingStatus is what to report for a start nobody waited for. An
// unrecognised status is passed through rather than overwritten, and the
// recognised ones are matched the way every other status comparison here
// matches, which is without regard to case.
func startingStatus(was string) string {
	if workload.IsStoppedWorkloadStatus(was) {
		return workload.WorkloadStatusSubmitted
	}

	return was
}

// nameTaken turns a create conflict into an error naming what owns the name.
// A 409 says only that something of that name is already there; the id is what
// the user needs next and the one thing they cannot see from here.
//
// What this deliberately does not do is deploy onto it. Nothing tells "the
// workload this project made, whose id failed to be written back" apart from
// "an unrelated workload that happens to share a name", and the two want
// opposite things. Adopting the first is how a room full of people deploying
// the same template all bind to whoever ran it first, are told their own
// deploy succeeded, and under --promote permanently lock a stranger's artifact.
// The plan they were shown said a workload would be created; nothing about the
// file would have reached the one they were given.
//
// So the run stops and hands the choice back, which costs one line in the
// manifest in the case where adopting would have been right.
func nameTaken(createErr error, workloadName, path, dirFlag string) error {
	if !isConflict(createErr) || workloadName == "" {
		return createErr
	}

	existing, err := listWorkloadsFn(conflictSearchLimit, 0, nil, "")
	if err != nil {
		// The conflict is the real story; a failure to look up what caused it
		// is a footnote that should not replace it.
		return createErr
	}

	for i := range existing {
		if existing[i].Name != workloadName {
			continue
		}

		// A workload a deploy cannot act on must not be recommended for
		// binding: advising 'set workloadId' against a terminated holder sends
		// the next run straight into that state's refusal, so the advice is the
		// one that refusal gives. An errored holder is not that any more: a
		// deploy onto it replaces what it is running, so binding is the way back.
		if workload.IsTerminatedWorkloadStatus(existing[i].Status) {
			return fmt.Errorf(
				"a workload named %s already exists (%s), is %s, and nothing was deployed onto it. "+
					"A deploy cannot act on it, so binding to it would only move this refusal. "+
					"If it is this project's dead workload, %s, then deploy again to take the name "+
					"back. %s. If it is not, rename this one in %s: %w",
				workloadName, existing[i].ID, strings.ToLower(existing[i].Status),
				deleteRemedy(existing[i].ID, dirFlag, ""), recreateNote, path, createErr)
		}

		return fmt.Errorf(
			"a workload named %s already exists (%s) and nothing was deployed onto it. "+
				"If it is this project's, set 'workloadId: %s' in %s, replacing any already there, "+
				"and deploy again, which will print "+
				"what would change before changing it. If it is not, rename this one in %s: %w",
			workloadName, existing[i].ID, existing[i].ID, path, path, createErr)
	}

	return createErr
}

// deleteRemedy is the recovery every dead-workload refusal spells out, one
// implementation so the wording cannot drift between them. clearedIn names the
// manifest whose binding the delete clears, which is only true when this
// project is bound to the workload being deleted. It is empty for a create
// conflict, which has no binding to clear.
func deleteRemedy(workloadID, dirFlag, clearedIn string) string {
	remedy := fmt.Sprintf("remove it with 'dr workload delete %s%s'", workloadID, dirFlag)
	if clearedIn != "" {
		remedy += ", which also clears the binding in " + clearedIn
	}

	return remedy
}

// recreateNote is what a delete-and-deploy actually costs, said rather than
// left to be discovered. The name survives, which is the whole reason
// "recreate" sounds like continuity; the id and the endpoint URL do not, and a
// URL that changes under live consumers is not something to find out about
// afterwards.
//
// It carries the consequence only, not the "deploy again" that precedes it, so
// each of the three refusals keeps its own imperative and all three can share
// this. A fixed sentence is a const here, like the package's other message text.
const recreateNote = "The replacement keeps the name, but it is a new workload with a new id " +
	"and a new endpoint URL, so anything calling the old URL has to be pointed at the new one"

// erroredCaveat is the hedge every message about an errored workload carries:
// errored is the one dead-looking state that can still recover, so advising
// its deletion with certainty would have a slow starter deleted mid-start.
func erroredCaveat(workloadID string) string {
	return fmt.Sprintf(
		"Check 'dr workload logs %s' first; a slow start can report errored and then recover. ",
		workloadID)
}

// conflictSearchLimit bounds the lookup behind a create conflict. Past this
// many workloads a name scan is the wrong tool, and the conflict itself is
// still reported.
const conflictSearchLimit = 100

// isConflict reports whether err is the API's 409.
func isConflict(err error) bool {
	var httpErr *drapi.HTTPError

	return errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusConflict
}

// settle waits for the workload to come up, records where it landed, and locks
// the artifact serving when the run asked for that.
//
// It is the end of a run. A wait that happens partway through one, such as the
// start a roll onto a stopped workload needs before it can begin, calls
// awaitRunning instead: locking is about the artifact left serving, and an
// artifact about to be rolled off is not it. Locking cannot be undone, so the
// distinction is not a tidiness one.
//
// want is what makes the lock safe as well as the report honest. lock makes
// result.ArtifactID permanent, and that is whatever the wait last saw: a wait
// that returned early would lock the artifact being rolled off, leaving it
// undeletable while the version actually serving stays a draft.
//
// It is also what puts verifyEndpoint after the cutover rather than inside it.
// Before this wait existed, a roll GETted the endpoint mid-swap and reported
// the version being replaced.
func settle(ctx context.Context, workloadID string, want workload.Serving, result Result, opts Options,
	report *reporter,
) (Result, error) {
	// Whether the drain wait actually happened decides what the endpoint line
	// below is allowed to claim. On an install without the proton route the
	// wait rests on the artifact alone, and the artifact moves about a minute
	// before the endpoint stops answering the old build, so a GET made there
	// can describe the version being rolled off.
	unconfirmed := ""
	want.OnUnconfirmed = func(reason string) { unconfirmed = reason }

	result, err := awaitRunning(ctx, workloadID, want, result, opts, report)
	if err != nil {
		return result, err
	}

	// One GET against the endpoint, reported and never fatal. Running means
	// the container started; with no probe written by default, whether
	// anything answers is a question nobody has asked yet.
	interrupted := verifyEndpoint(result, unconfirmed, report)

	return finishSettle(result, interrupted, opts, report)
}

// finishSettle is the last step of a settle: the lock, when one was asked
// for. It is its own function so the one decision in it can be tested without
// a terminal to interrupt.
//
// An interrupt during the endpoint check does not fail the deploy — the
// rollout finished, and the workload is serving — but it does withhold the
// lock. Locking is the one irreversible step of the run, and taking it after
// the user asked the run to stop is the opposite of what the keystroke meant.
// The deploy stays a success, the run says the lock was not taken, and the
// summary's locked=false carries the same fact to anything reading JSON.
func finishSettle(result Result, interrupted bool, opts Options, report *reporter) (Result, error) {
	if !opts.Lock {
		return result, nil
	}

	if interrupted {
		report.say("  %s\n", tui.WarnStyle.Render("⚠ --promote skipped: interrupted."))
		report.say("    %s\n", tui.HintStyle.Render(
			"The artifact is running and unlocked. Run 'dr workload promote' to make it permanent."))

		return result, nil
	}

	return lock(result, report)
}

// awaitRunning waits for the workload to come up and records where it landed.
//
// want says what the wait has to see. A roll names its candidate and asks for
// the drain, because the workload reports "running" for the whole of a swap and
// the status alone would settle the wait too early; a resize asks for the drain
// with no artifact to name; a create and a start ask for neither.
func awaitRunning(
	ctx context.Context,
	workloadID string,
	want workload.Serving,
	result Result,
	opts Options,
	report *reporter,
) (Result, error) {
	var final held[workload.Workload]

	label := waitLabel(want, result)

	err := report.wait(ctx, label, func(ctx context.Context, note tui.Noter) error {
		wl, waitErr := waitWorkloadFn(ctx, workloadID, want, opts.PollInterval, opts.PollTimeout,
			progress(strings.ToLower(label), opts, report, note))
		final.set(wl)

		return waitErr
	})

	// An abandoned wait saw a workload — the poll loop hands back its last
	// read alongside the cancellation — but what it saw is the rollout
	// mid-flight, which for a roll is the version being replaced. Recording
	// that would put the outgoing artifact and endpoint in the summary and in
	// the JSON envelope of a deploy nobody waited for, under a status that
	// reads as arrived. A timeout is different: it waited the whole way and
	// where it got to is the finding, so that one still reports.
	if f := final.get(); f != nil && !Interrupted(err) {
		result.Status = f.Status
		result.Endpoint = f.Endpoint
		result.ArtifactID = f.ArtifactID
	}

	if err != nil {
		return result, err
	}

	if workload.IsWorkloadErrorStatus(result.Status) {
		return result, fmt.Errorf("workload %s finished as %s; check 'dr workload logs %s'",
			workloadID, result.Status, workloadID)
	}

	return result, nil
}

// waitLabel names what is actually being waited for.
//
// A workload that never stopped running makes "waiting for the workload to run"
// describe a wait that was over before it began, which is how this bug read as
// a success. Both paths that replace a generation have that shape, so the label
// keys on AwaitDrain rather than on the artifact: a resize waits out a drain
// with no artifact to name, and would otherwise keep the wording the roll just
// stopped using.
//
// result.ArtifactID still names the outgoing version at this point, by settle's
// ordering, which is what tells a roll from a start onto the same version.
func waitLabel(want workload.Serving, result Result) string {
	if !want.AwaitDrain {
		return "Waiting for the workload to run"
	}

	if want.ArtifactID == "" {
		return "Waiting for the new settings to serve"
	}

	if want.ArtifactID == result.ArtifactID {
		return "Waiting for the workload to run"
	}

	return "Waiting for the new version to serve"
}

// budgetLeft is opts with the poll timeout reduced by what a run has already
// spent on it.
//
// A roll waits twice: once on the replacement, once on the handover. Each used
// to take opts.PollTimeout in full, which was invisible while the second wait
// returned on its first poll and is not now that it sits through a drain. A
// --poll-timeout of ten minutes meant ten, not twenty, and a CI budget set
// against the flag should still hold.
//
// A floor is kept so a first wait that used the whole budget still gives the
// second one long enough to say something better than "timeout".
func budgetLeft(opts Options, since time.Time) Options {
	if opts.PollTimeout <= 0 {
		return opts
	}

	left := opts.PollTimeout - time.Since(since)
	if left < minPollBudget {
		left = minPollBudget
	}

	opts.PollTimeout = left

	return opts
}

// minPollBudget is what a wait gets when the one before it spent everything.
const minPollBudget = 30 * time.Second

// progress narrates a long wait, in whichever way the output it is going to
// can carry.
//
// A phase prints nothing until it ends, so without this the longest phase in
// the deploy emits no bytes at all: on a live rollout it sat for eight and a
// half minutes, which from outside is indistinguishable from a hang.
//
// With a spinner the narration is the label's own suffix, rewritten on every
// poll. That path used to get nothing — this returned nil whenever a spinner
// was drawn, on the grounds that the spinner was already moving — which left
// the one reader who is definitely watching with a glyph that says only that
// the process is alive. Its own comment said the interval was "short enough
// that nobody reaches for Ctrl-C"; it was disabled on the path where somebody
// did.
func progress(label string, opts Options, report *reporter, note tui.Noter) func(*workload.Workload) {
	return narrate(label, opts, report, note, func(wl *workload.Workload) string {
		return "the workload is " + wl.Status
	})
}

// rolloutProgress is progress for the waits that follow a replacement rather
// than the workload: the rollout a new version rides in on, and the one a
// sizing change starts.
func rolloutProgress(label string, opts Options, report *reporter, note tui.Noter) func(*workload.Replacement) {
	return narrate(label, opts, report, note, func(r *workload.Replacement) string {
		return "the rollout is " + r.Status
	})
}

// narrate builds the per-poll callback a wait says it is still alive with.
// state is the only part that differs between the things being waited on, and
// is never handed a nil: both poll loops call their tick only after a
// successful read.
//
// Elapsed time, never the version being waited for. Naming that reads as
// though it had arrived, which is the opposite of the question this answers:
// the wait is progressing, not stuck.
func narrate[T any](
	label string,
	opts Options,
	report *reporter,
	note tui.Noter,
	state func(T) string,
) func(T) {
	if opts.PollInterval <= 0 {
		return nil
	}

	started := phaseClock()

	// On a terminal the spinner is already rendering the label, so this goes
	// in the parentheses after it and is rewritten on every poll. Anywhere
	// else there is nothing to rewrite, so it is a whole line, carrying the
	// label because it prints before the checkmark it belongs to — unlabelled,
	// it would sit under the previous phase's tick and read as that one's.
	if opts.Spinner {
		return func(v T) {
			note(fmt.Sprintf("%s so far; %s",
				phaseClock().Sub(started).Truncate(time.Second), state(v)))
		}
	}

	every := int(heartbeatEvery / opts.PollInterval)
	if every < 1 {
		every = 1
	}

	ticks := 0

	return func(v T) {
		ticks++

		if ticks%every != 0 {
			return
		}

		report.say("    %s\n", tui.HintStyle.Render(fmt.Sprintf(
			"%s, %s so far; %s",
			label, phaseClock().Sub(started).Truncate(time.Second), state(v))))
	}
}

// heartbeatEvery is how often a silent wait says it is still there. Long
// enough not to bury a CI log, short enough that nobody reaches for Ctrl-C.
const heartbeatEvery = 30 * time.Second

// lock makes the live artifact permanent. It runs only after the workload is
// serving, because locking is one-way: locking an artifact that never came up
// would leave something undeletable behind and a workload that cannot be
// rolled off it.
func lock(result Result, report *reporter) (Result, error) {
	// Already locked, either by a roll onto locked production or before the
	// workload was stopped. Locking twice is not a no-op at the platform.
	if result.Locked {
		return result, nil
	}

	if result.ArtifactID == "" {
		return result, errors.New("cannot promote: the platform did not report which artifact is running")
	}

	// The workload's own promote route, not the artifact's lock: it locks what
	// the workload is serving right now, which is the whole question.
	var promoted *workload.Workload

	err := report.run("Promoting the workload", func() error {
		w, promoteErr := promoteWorkloadFn(result.WorkloadID)
		promoted = w

		return promoteErr
	})
	if err != nil {
		return result, fmt.Errorf("workload %s is running, but artifact %s could not be locked: %w",
			result.WorkloadID, result.ArtifactID, err)
	}

	// The route answers with what it locked, which is the artifact to report.
	if promoted != nil && promoted.ArtifactID != "" {
		result.ArtifactID = promoted.ArtifactID
	}

	result.Locked = true

	return result, nil
}

// defaultCodeChange measures the working tree against what the platform
// already holds, by asking the sync engine for its own plan.
//
// The engine acquires the project lock between planning and executing, so
// this closes it immediately: nothing here is going to sync, and holding the
// lock across a build would block the very command that comes next.
//
// DryRun is what makes this safe to ask of a locked artifact. The engine
// refuses to sync into one, and rightly, but this is a measurement rather than
// a sync: the count it produces is what tells the deploy to mint a new version
// and roll onto it. A refusal here would refuse that deploy, which is the only
// way past a lock.
func defaultCodeChange(loaded Loaded, live Live) (change CodeChange, err error) {
	mode := loaded.Manifest.BuildMode()
	if mode != manifest.BuildModeDockerfile && mode != manifest.BuildModeGenerated {
		// A published image has no code to sync, and a file bound by artifact
		// id says nothing about how the image is made.
		return CodeChange{}, nil
	}

	// Read the ignore file here rather than off the engine below. The first
	// deploy of an unlinked project never builds one, and that is exactly the
	// run where someone who has just cloned a project carrying the old name
	// needs to hear it is going away.
	notice := ignoreFileNotice(loaded.Target.Dir)

	if !loaded.Target.Exists() {
		// Nothing has ever been synced from here, so everything is new.
		return CodeChange{Applies: true, FirstDeploy: true, IgnoreNotice: notice}, nil
	}

	engine, err := sync.New(loaded.Target, sync.Options{DryRun: true, Yes: true})
	if err != nil {
		return CodeChange{}, fmt.Errorf("cannot inspect the working tree: %w", err)
	}

	// A lock that will not release is not a detail to swallow: the build and
	// the sync that come next take the same lock, so the run would fail later
	// with a message about someone else holding it.
	defer func() {
		if closeErr := engine.Close(); closeErr != nil && err == nil {
			change, err = CodeChange{}, fmt.Errorf("cannot release the project lock: %w", closeErr)
		}
	}()

	plan, err := engine.Plan()
	if err != nil {
		return CodeChange{}, fmt.Errorf("cannot compare the working tree with the last deploy: %w", err)
	}

	return CodeChange{
		Applies: true,
		Files:   len(plan.Uploads) + len(plan.Deletes),
		// The plan rides along beside its count so --diff can name the files
		// rather than only counting them, rendered by the sync command's own
		// plan printer. It is data, not engine state, so it survives the
		// Close below.
		SyncPlan:     plan,
		IgnoreNotice: notice,
		ImageStale:   imageStale(loaded.Target, live),
		Unserved:     unserved(loaded.Target, live),
		// The engine says so rather than this asking a second time: it fetched
		// the artifact to build the plan, and a locked one is the reason it
		// left a notice at all.
		LinkLocked: engine.LockedNotice() != "",
	}, nil
}

// imageStale reports that the running version's image was built from code the
// artifact has since been pointed away from. `dr artifact code sync` moves what
// the artifact claims without touching the working tree, so a deploy changing
// only an environment variable would otherwise inherit an image built before
// that sync and report success.
//
// Every answer it cannot establish is stale. The record is absent for every
// project until its next build, and saying "not stale" there would put exactly
// those runs on the fast path unchecked, where nothing would ever write the
// record that ends it. Saying "stale" costs one build, and then it opens.
func imageStale(t wapi.Target, live Live) bool {
	if !projectLinkedFn(t) {
		return true
	}

	cfg, err := loadProjectFn(t)
	if err != nil || cfg.LastBuiltVersionID == nil {
		return true
	}

	// No code reference on the running version is the same unknown from the
	// other side: nothing says the image matches it.
	return live.CodeVersionID == "" || *cfg.LastBuiltVersionID != live.CodeVersionID
}

// unserved reports that a deploy from this checkout pushed code into a new
// version and never saw the workload serve it.
//
// A roll links the project to the new version and marks it pending before it
// pushes, so a run that dies after the push and before the rollout leaves the
// mark, and the link and the last push one version ahead of the workload. The
// tree then matches the push and the spec matches the running version, so
// without this the next run reported the project up to date while the endpoint
// went on serving the old code. Saying so makes the next run roll, and the roll
// picks up the version that run left behind, along with any build of it that
// finished.
//
// The mark is what keeps this from undoing someone else's deploy. Another
// checkout, a CI job or a rollback in the UI also leave this checkout's link
// and last push behind the workload, and without the mark a run with nothing
// to do would roll this checkout's older version back out. A version this
// checkout has seen serve carries no mark, so those runs stay up to date.
//
// The code is compared as well as the link, against the running version
// rather than the record of the last build. A roll that changed only the spec
// leaves a pending version holding the code already running, which is a roll
// the spec drives on its own and no reason to build. And a run that saw its
// build finish and then failed to roll out, or died before asking, leaves the
// build record matching the push and the workload behind it.
//
// Unlike imageStale, an answer it cannot establish is no. This decides whether
// a run rolls at all, so a record that is missing or unreadable would roll
// every run for as long as it stayed that way.
func unserved(t wapi.Target, live Live) bool {
	if live.CodeVersionID == "" || !projectLinkedFn(t) {
		return false
	}

	cfg, err := loadProjectFn(t)
	if err != nil || cfg.LastSyncedVersionID == nil || deref(cfg.PendingRolloutArtifactID) != cfg.ArtifactID {
		return false
	}

	return cfg.ArtifactID != live.ArtifactID && *cfg.LastSyncedVersionID != live.CodeVersionID
}

// clearServedRollout drops the pending mark once the workload runs the version
// it names. That is a roll this run saw promoted, or one an earlier run left in
// flight and the platform finished since. Left in place, it would make a later
// run read someone else's newer deploy as this checkout's unfinished one.
//
// Best effort: a mark that stays only means the next run that sees the version
// serving clears it instead.
func clearServedRollout(t wapi.Target, servingArtifactID string) {
	if servingArtifactID == "" || !projectLinkedFn(t) {
		return
	}

	cfg, err := loadProjectFn(t)
	if err != nil || deref(cfg.PendingRolloutArtifactID) != servingArtifactID {
		return
	}

	cfg.PendingRolloutArtifactID = nil

	if err := saveProjectFn(t, cfg); err != nil {
		log.Debug("cannot clear the pending rollout mark", "project_dir", t.Dir, "err", err)
	}
}

// ignoreFileNotice is the deprecation line for this project, empty when there
// is nothing to say.
//
// A read failure is not this function's problem: it is only deciding whether
// a sentence gets printed, and the sync that follows opens the same file and
// fails with a proper message if it cannot be read.
func ignoreFileNotice(projectDir string) string {
	m, err := ignore.New(projectDir)
	if err != nil {
		return ""
	}

	return m.Notice()
}
