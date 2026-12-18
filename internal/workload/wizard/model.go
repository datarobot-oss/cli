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

package wizard

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/datarobot/cli/internal/workload"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/wapi"
)

// screen is one question. The order here is the order of the design's
// screens; which ones a given run visits depends on the answers.
type screen int

const (
	screenBinding screen = iota
	screenName
	screenKind
	screenA2A
	screenSource
	screenExecEnv
	screenEntrypoint
	screenImage
	screenSettings
	screenEnv
	screenConfirm
	// screenDirectory is conditional and first when shown: it exists only
	// when the directory looks like the wrong place to run setup from and
	// there are subdirectories to offer instead. Everything Detect suggests
	// hangs off the answer, so nothing else may be asked before it.
	screenDirectory
)

// flow is the wizard: one model for every screen, because the screens share
// one answer set and back-navigation between them has to be free.
type flow struct {
	detected  Detected
	workloads []workload.Workload
	// offer is the Detected the directory question was built from, frozen at
	// construction: acceptDirectory re-points detected at the chosen tree,
	// and rebuilding the offer from that tree would make the question
	// unanswerable a second time — Escape must find the original candidates,
	// not the choice's own (empty) ones.
	offer Detected
	// pendingBind is a workload id a flag named, fetched by Init before the
	// first screen so a flag-driven bind downloads the live spec exactly as
	// the picker would.
	pendingBind string
	// execEnvs is the base-image list once it has been fetched. It is kept so
	// walking back to that screen shows the list again instead of an empty
	// table: back-navigation re-enters a screen but does not re-run the work
	// that filled it.
	execEnvs []workload.ExecutionEnvironment

	// draft accumulates the answers. live is the workload being bound to,
	// nil when a new one is being created; a prepared spec file sets it too,
	// since the confirm screen and the write treat the file like a bound
	// workload's documents.
	draft manifest.Draft
	live  *manifest.Live
	// prepared marks a run on a spec file: the screens the file answers are
	// skipped, and preparedRuntime says the sizing is among them.
	prepared        bool
	preparedRuntime bool

	// answers is what the flags said, kept because some of it is needed after
	// the run has started: binding downloads the live spec mid-flow, and the
	// answers have to be layered over it rather than replaced by it.
	answers Answers

	// at is the current screen; history is what Back walks, so a skipped
	// screen is skipped in both directions without a second rule set.
	at      screen
	history []screen

	choice   choice
	envTable envTable
	picker   rowTable
	inputs   []textinput.Model
	// focus is the settings screen's cursor: a field index, or advancedStop
	// when the row that opens the rest of the screen is what is focused.
	focus int
	// advancedOpen is whether that row is open. It survives leaving the screen
	// and coming back, so back-navigation returns to the screen the user left
	// rather than folding their own fields away again.
	advancedOpen bool
	// focusCmd parks the cursor-blink command from a focus change that happened
	// somewhere with no tea.Cmd to return, so the caller that does have one can
	// hand it on.
	focusCmd tea.Cmd

	// loading is the message shown while a screen waits on the network.
	loading string
	// failed is the last error, shown in place until the user moves.
	failed error

	// content is the manifest the confirm screen is showing, and diff is what
	// it changes when a live workload is bound.
	content []byte
	diff    string
	// preview scrolls whichever of those two the confirm screen shows. A
	// manifest is routinely taller than the terminal once a bound workload
	// brings its sidecars and environment across, and agreeing to a file you
	// cannot read to the end is not consent.
	preview viewport.Model

	// fatal ends the run with a reason rather than as a cancellation, for the
	// failures no screen can recover from.
	fatal error

	// imports is what storing the secrets did, read once the flow has ended
	// and the terminal is back. imported stops a second attempt: the confirm
	// screen can be reached twice, and a credential already stored must not be
	// stored again under a second name.
	imports  Import
	imported bool

	// dryRun stops the confirm screen storing anything. A run that promises
	// to write no file must not leave a credential behind either, and a
	// credential outlives the run that made it.
	dryRun bool

	// handEdited records that the confirm screen's [e] was used, so the file
	// about to be written is the user's bytes rather than a render of the
	// draft. It decides how the credential ids get in: re-rendering would
	// throw the edit away.
	handEdited bool

	// nameGiven distinguishes a name the user chose from the one the
	// directory suggested, so returning to the screen shows the answer that
	// was given there and never re-offers a suggestion as a typed value.
	nameGiven bool

	width, height int
	cancelled     bool
	done          bool
}

// liveLoadedMsg carries the downloaded workload, or the reason it could not
// be downloaded.
type liveLoadedMsg struct {
	live manifest.Live
	err  error
}

// execEnvsLoadedMsg carries the base images the picker offers.
type execEnvsLoadedMsg struct {
	environments []workload.ExecutionEnvironment
	err          error
}

// editedMsg carries the manifest as the user's editor left it.
type editedMsg struct {
	content []byte
	err     error
}

// secretsStoredMsg carries the variables with their credential ids filled in,
// and the record of which of them made it.
type secretsStoredMsg struct {
	vars   []manifest.EnvVar
	report Import
}

func newFlow(detected Detected, workloads []workload.Workload, answers Answers) flow {
	f := flow{detected: detected, workloads: workloads, answers: answers, pendingBind: answers.WorkloadID}

	f.startFrom(answers.draftOrPartial(detected))

	f.at = f.first(answers)
	if f.at == screenDirectory {
		f.offer = detected
	}

	f.enter(f.at)

	// Only a flag the wizard cannot ask about is worth reporting on arrival.
	// "No Dockerfile, so the image source cannot be guessed" is a headless
	// error: interactively it is simply the question Q4 is about to ask, and
	// showing it on the first screen makes the wizard open on a complaint
	// about something the user has not been asked yet.
	f.failed = answers.check()

	// A flag-named workload is fetched behind a loading view — but not while
	// the directory question is on screen: the view would swallow every key
	// and the question would never be seen (the fetch is deferred to the
	// answer instead, see acceptDirectory and Init).
	if f.pendingBind != "" && f.at != screenDirectory {
		f.loading = "Reading workload " + f.pendingBind + "…"
	}

	return f
}

// withPrepared turns the flow into a run on a spec file: the file is the
// live document, the flags are layered over its defaults as they are over a
// bound workload's, and the first screen is the name when the file has none.
func (f flow) withPrepared(p Prepared) flow {
	live := p.Live

	f.live = &live
	f.prepared = true
	f.preparedRuntime = p.HasRuntime
	f.draft = f.answers.partialApplyTo(live.Defaults(), f.detected)
	f.nameGiven = f.draft.Name != ""
	f.history = nil
	f.at = f.first(f.answers)
	f.enter(f.at)

	// A build the directory cannot support is the headless refusal; on a
	// terminal the source screen that would say so is skipped, so it is
	// said here, before anything is asked.
	if f.at != screenDirectory {
		f.failed = f.preparedBuildFailure()
	}

	// A file that answers everything opens on the confirm screen, which is
	// rendered on arrival rather than on entry.
	if f.at == screenConfirm && f.failed == nil {
		if err := f.render(); err != nil {
			f.failed = err
		}
	}

	return f
}

// checkPrepared is what confirm asks of a spec file before Enter can store a
// secret for it: the build check again, since the failure set on entry is
// cleared by the first keystroke and the screen that would refuse the build
// is the one the file skips, and the ledger, which a hand-written spec fails
// easily. A credential created for a file that is then refused would outlive
// the run with nothing pointing at it.
func (f flow) checkPrepared(content []byte) error {
	if !f.prepared {
		return nil
	}

	if err := f.preparedBuildFailure(); err != nil {
		return err
	}

	return checkRendered(content, f.detected.Target.Dir, authorUser)
}

// preparedBuildFailure is the build problem the spec file has in this
// directory, nil when there is none.
func (f flow) preparedBuildFailure() error {
	if problem := preparedBuildProblem(f.detected, f.draft); problem != "" {
		return errors.New(problem)
	}

	return nil
}

// bound reports a run on a workload that exists: the notes that say "in use"
// and the diff against what is running are about one of those, not about a
// spec file, which is as new as a fresh setup.
func (f flow) bound() bool {
	return f.live != nil && !f.prepared
}

// preparedSkips reports the screens a spec file already answers.
func (f flow) preparedSkips(at screen) bool {
	if !f.prepared {
		return false
	}

	switch at {
	case screenKind, screenA2A, screenSource, screenExecEnv, screenEntrypoint, screenImage:
		return true
	case screenSettings:
		return f.preparedRuntime
	case screenBinding, screenName, screenEnv, screenConfirm, screenDirectory:
		return false
	}

	return false
}

// skipPrepared walks forward past the screens the spec file answers, taking
// each skipped screen's own branch so the questions after it still come up.
func (f flow) skipPrepared(next screen) screen {
	for f.preparedSkips(next) {
		at := f
		at.at = next
		next = at.after()
	}

	return next
}

// after is where the flow goes from its current screen, before any skip.
func (f flow) after() screen {
	if next, ok := f.branch(); ok {
		return next
	}

	return nextScreen[f.at]
}

// startFrom installs a draft built from this run's flags, at the start and
// again whenever the flow starts over. The name question starts over with it:
// a name typed for the draft being replaced went with that draft, so only a
// --name still counts as given. That flag is an answer the user gave and the
// screen shows it as a value; the suggestion a fresh draft carries is a
// placeholder, and left marked as given it would come back looking typed,
// one reflexive Enter away from naming a deployed workload "src".
func (f *flow) startFrom(draft manifest.Draft) {
	f.draft = draft
	f.nameGiven = f.answers.Name != ""
}

// defaultDraft is where a run starts when nothing else has been said: the
// project's own suggestions and the documented defaults.
func defaultDraft(detected Detected) manifest.Draft {
	return Answers{}.partialDraft(detected)
}

// first picks the opening screen. The directory question, when it exists,
// comes before everything: a bound workload still syncs its code from here,
// and every suggestion the other screens show was read from this directory.
func (f flow) first(answers Answers) screen {
	if f.detected.SuspectDir() && len(f.detected.Candidates) > 0 {
		return screenDirectory
	}

	return f.firstQuestion(answers)
}

// firstQuestion picks the first ordinary screen. Binding is skipped when
// there is nothing to bind to, or when a flag already said which workload
// this is.
func (f flow) firstQuestion(answers Answers) screen {
	// A prepared spec names the workload or does not; everything else it
	// says is skipped on the way to what it leaves open.
	if f.prepared {
		if f.draft.Name == "" {
			return screenName
		}

		return f.skipPrepared(afterName())
	}

	// A named workload is fetched by Init, and the questions resume after
	// the name once it arrives.
	if answers.WorkloadID != "" {
		return afterName()
	}

	if len(f.workloads) == 0 || answers.Name != "" {
		return screenName
	}

	return screenBinding
}

func (f flow) Init() tea.Cmd {
	if f.pendingBind == "" {
		return nil
	}

	// The directory answer decides which tree the bound workload syncs from,
	// so it comes first; acceptDirectory starts this fetch once it is given.
	if f.at == screenDirectory {
		return nil
	}

	return fetchLiveCmd(f.pendingBind)
}

// resizeComponents refits whatever has been built to the terminal's real
// size. Each component fixes its columns and height when it is constructed,
// and the first size message arrives after the opening screen already exists,
// so recording the numbers alone would leave that screen at the fallback for
// its whole life and later resizes would never reach the current screen
// either. Everything built so far is refitted rather than only the visible
// one, so walking back to a screen does not find it at the old size.
func (f *flow) resizeComponents() {
	f.picker.resize(f.width, f.height)
	f.envTable.resize(f.width, f.height)

	if len(f.content) > 0 {
		f.buildPreview()
	}
}

// fetchLiveCmd downloads a workload so the file can say everything it says.
func fetchLiveCmd(workloadID string) tea.Cmd {
	return func() tea.Msg {
		live, err := FetchLive(workloadID)

		return liveLoadedMsg{live: live, err: err}
	}
}

func (f flow) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		f.width, f.height = msg.Width, msg.Height
		f.resizeComponents()

		return f, nil

	case liveLoadedMsg:
		return f.liveLoaded(msg)

	case execEnvsLoadedMsg:
		return f.execEnvsLoaded(msg)

	case editedMsg:
		return f.edited(msg)

	case secretsStoredMsg:
		return f.secretsStored(msg)

	case tea.KeyMsg:
		return f.key(msg)
	}

	return f.delegate(msg)
}

// key routes a keystroke: navigation first, then whatever the current screen
// makes of it.
func (f flow) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if f.loading != "" {
		return f, nil
	}

	if f.routeToPicker(msg) {
		return f, nil
	}

	f.failed = nil

	if f.at == screenSettings && msg.String() == advancedKey {
		// Assigned before returning, not called inside the return list: the
		// call mutates f through a pointer receiver, and Go does not specify
		// whether the f being returned is copied before or after it runs.
		cmd := f.toggleAdvanced()

		return f, cmd
	}

	switch msg.String() {
	case "esc":
		return f.back()
	case "enter":
		// On the advanced row enter is the row's own action. The screen is
		// still submitted with enter from any of its fields, which is where the
		// cursor starts.
		if f.onAdvancedRow() {
			cmd := f.toggleAdvanced()

			return f, cmd
		}

		return f.advance()
	}

	if f.at == screenConfirm && msg.String() == "e" {
		return f, f.openEditor()
	}

	return f.delegate(msg)
}

// routeToPicker gives a picker screen first refusal on a key, because typing
// narrows the list. Enter and esc stay with the flow: enter selects the row,
// and esc clears a filter before it goes back.
func (f *flow) routeToPicker(msg tea.KeyMsg) bool {
	if f.at != screenBinding && f.at != screenExecEnv {
		return false
	}

	if msg.String() == "esc" {
		return f.picker.clearFilter()
	}

	if msg.Type == tea.KeyEnter {
		return false
	}

	return f.picker.update(msg)
}

// delegate hands the message to whichever component the current screen shows.
func (f flow) delegate(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch f.at {
	case screenBinding, screenExecEnv:
		if key, ok := msg.(tea.KeyMsg); ok {
			f.picker.update(key)
		}

		return f, nil

	case screenKind, screenA2A, screenSource, screenEnv, screenDirectory:
		if key, ok := msg.(tea.KeyMsg); ok {
			f.updateSelection(key)
		}

		return f, nil

	case screenName, screenEntrypoint, screenImage, screenSettings:
		return f.delegateToInput(msg)

	case screenConfirm:
		var cmd tea.Cmd

		f.preview, cmd = f.preview.Update(msg)

		return f, cmd
	}

	return f, nil
}

// delegateToInput routes a message on the text-entry screens: to the focus
// ring when the key moves between fields, and to the focused field otherwise.
func (f flow) delegateToInput(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, isKey := msg.(tea.KeyMsg)

	if isKey && f.at == screenSettings && isFocusKey(key) {
		cmd := f.moveFocus(key)

		return f, cmd
	}

	// The advanced row is not a field, so a keystroke on it has nowhere to be
	// typed. Without this it would go into whichever input the index happened
	// to reach, or panic on the one it does not have. Only keystrokes are
	// swallowed: everything else routed here belongs to a component that is
	// still on screen, and dropping it would end whatever it is driving.
	if isKey && f.onAdvancedRow() {
		return f, nil
	}

	if f.focus < 0 {
		return f, nil
	}

	var cmd tea.Cmd

	f.inputs[f.focus], cmd = f.inputs[f.focus].Update(msg)

	return f, cmd
}

// updateSelection routes a key to whichever selection component the current
// screen shows.
func (f *flow) updateSelection(key tea.KeyMsg) {
	if f.at == screenEnv {
		f.envTable.update(key)

		return
	}

	f.choice.update(key)
}

// back returns to the previous screen, or cancels when there is none: esc on
// the first screen is the same "write nothing" the confirm screen offers.
func (f flow) back() (tea.Model, tea.Cmd) {
	if len(f.history) == 0 {
		f.cancelled = true

		return f, tea.Quit
	}

	f.at = f.history[len(f.history)-1]
	f.history = f.history[:len(f.history)-1]
	f.enter(f.at)

	// Arriving is arriving, whichever direction it came from: a screen that
	// fills itself on arrival has to do so on the way back too.
	return f, f.onEnter(f.at)
}

// advance records the current screen's answer and moves on. A screen that
// cannot accept its answer keeps the user where they are, with the reason.
func (f flow) advance() (tea.Model, tea.Cmd) {
	cmd, err := f.accept()
	if err != nil {
		f.failed = err

		// A refusal still moves the cursor to the field it is about, and the
		// blink that goes with it has to be scheduled or the caret sits frozen
		// in a field the user is being asked to edit.
		return f, f.takeFocusCmd()
	}

	if cmd != nil {
		return f, cmd
	}

	if f.at == screenConfirm {
		if f.failed != nil || len(f.content) == 0 {
			// render() failed on the way in. Ending as a cancellation would
			// replace the reason on screen with "nothing was written", so the
			// reason is carried out instead.
			f.fatal = f.renderFailure()

			return f, tea.Quit
		}

		f.done = true

		return f, tea.Quit
	}

	next := f.next()
	f.history = append(f.history, f.at)
	f.at = next
	f.enter(next)

	// onEnter mutates f (it can set the loading state), so it runs before the
	// model is returned rather than inside the return expression.
	cmd = f.onEnter(next)

	return f, cmd
}

// askKind is whether the wizard asks service or agent. Agents are in private
// preview, so the question is skipped and the manifest says service; the
// screen, the A2A screen after it and the --type flag stay in place for when
// agents leave preview, and tests about those screens switch this back on.
var askKind = false

// afterName is where the questions go once the workload is named, or bound:
// the kind screen when it is asked, the image source otherwise.
func afterName() screen {
	if askKind {
		return screenKind
	}

	return screenSource
}

// nextScreen is the flow when the answer does not change it.
var nextScreen = map[screen]screen{
	screenBinding:    screenName,
	screenName:       screenKind,
	screenKind:       screenSource,
	screenA2A:        screenSource,
	screenSource:     screenSettings,
	screenExecEnv:    screenEntrypoint,
	screenEntrypoint: screenSettings,
	screenImage:      screenSettings,
	screenSettings:   screenConfirm,
	screenEnv:        screenConfirm,
	screenConfirm:    screenConfirm,
}

// renderFailure is why the confirm screen has nothing to write.
func (f flow) renderFailure() error {
	if f.failed != nil {
		return f.failed
	}

	return errors.New("nothing to write: the manifest could not be rendered")
}

// next is the flow: the table above, plus the four answers that change it.
func (f flow) next() screen {
	return f.skipPrepared(f.after())
}

// branch is the four answers that change where the flow goes next.
func (f flow) branch() (screen, bool) {
	switch f.at {
	case screenDirectory:
		// The flow restarts where it would have begun: the answer decided
		// what every later screen suggests, not where the questions go.
		return f.firstQuestion(f.answers), true
	case screenBinding:
		// A bound workload is already named.
		return afterName(), f.live != nil
	case screenName:
		return afterName(), true
	case screenKind:
		return screenA2A, f.draft.Type == manifest.TypeAgent
	case screenSource:
		return f.afterSource()
	case screenSettings:
		// --skip-env is an answer, not a headless-only shortcut: showing the
		// screen anyway would ask a question the user already declined, and
		// accepting it refills the EnvVars the flag deliberately emptied.
		return screenEnv, f.detected.HasEnvFile() && !f.answers.SkipEnv
	case screenA2A, screenExecEnv, screenEntrypoint, screenImage, screenEnv, screenConfirm:
		// These always go where the table says.
		return 0, false
	}

	return 0, false
}

func (f flow) afterSource() (screen, bool) {
	switch f.draft.Build.Mode {
	case manifest.BuildModeGenerated:
		return screenExecEnv, true
	case manifest.BuildModeImage:
		return screenImage, true
	default:
		return 0, false
	}
}

// accepting maps each screen to what recording its answer means. Screens
// absent from the table (the confirm screen) have nothing to record.
var accepting = map[screen]func(*flow) (tea.Cmd, error){
	screenDirectory:  (*flow).acceptDirectory,
	screenBinding:    (*flow).acceptBinding,
	screenName:       (*flow).acceptName,
	screenKind:       (*flow).acceptKind,
	screenA2A:        (*flow).acceptA2A,
	screenSource:     (*flow).acceptSource,
	screenExecEnv:    (*flow).acceptExecEnv,
	screenEntrypoint: (*flow).acceptEntrypoint,
	screenImage:      (*flow).acceptImage,
	screenSettings:   (*flow).acceptSettings,
	screenEnv:        (*flow).acceptEnv,
	screenConfirm:    (*flow).acceptConfirm,
}

// acceptConfirm stores the secrets, and is the last thing that happens before
// the file is written.
//
// Here rather than when the env table is left, because a credential outlives
// the run that created it: someone who walks the wizard to the end and then
// cancels should not have left a secret on the platform. The cost is that the
// confirm screen shows the reference carrying the placeholder while the file
// written a moment later carries the id. That is the right way round; the
// screen is where a secret's value could leak, and no value is on it either
// way.
func (f *flow) acceptConfirm() (tea.Cmd, error) {
	// A dry run stores nothing, the same as the headless path. The references
	// keep their placeholders, which is what a file nobody created a
	// credential for should say.
	if f.imported || f.dryRun || pendingSecrets(f.draft.EnvVars) == 0 {
		return nil, nil
	}

	f.loading = "Storing secrets…"

	vars, detected, name := f.draft.EnvVars, f.detected, f.draft.Name

	return func() tea.Msg {
		stored, report := importSecrets(vars, detected, name, nil, Options{}.remedy("--sync-env"))

		return secretsStoredMsg{vars: stored, report: report}
	}, nil
}

// secretsStored records the ids and puts them in the file, so what is written
// is what was on screen with the placeholders resolved. A failure now is
// fatal: the credentials exist, and ending as a cancellation would say nothing
// happened.
func (f flow) secretsStored(msg secretsStoredMsg) (tea.Model, tea.Cmd) {
	f.loading = ""
	f.imported = true
	f.imports = msg.report
	f.draft.EnvVars = msg.vars

	if err := f.resolveContent(); err != nil {
		f.fatal = err

		return f, tea.Quit
	}

	f.done = true

	return f, tea.Quit
}

// resolveContent puts the new credential ids into what is about to be written.
//
// A file nobody touched is re-rendered from the draft, which now carries them.
// One edited by hand on the confirm screen is not: re-rendering would throw
// that edit away silently, at the last moment before the write, including any
// credential id the user pasted in themselves. The placeholders in their own
// bytes are rewritten instead.
func (f *flow) resolveContent() error {
	if !f.handEdited {
		return f.render()
	}

	resolved, err := manifest.ResolveCredentials(f.content, credentialIDs(f.draft.EnvVars))
	if err != nil {
		return err
	}

	f.content = resolved

	return f.rediff()
}

// credentialIDs is the id stored for each variable, by variable name.
func credentialIDs(vars []manifest.EnvVar) map[string]string {
	ids := make(map[string]string, len(vars))

	for _, v := range vars {
		if v.Secret && v.CredentialID != "" {
			ids[v.Name] = v.CredentialID
		}
	}

	return ids
}

// accept validates and records the current screen's answer. A non-nil command
// means the answer needs the network before the flow can move.
func (f *flow) accept() (tea.Cmd, error) {
	accept, ok := accepting[f.at]
	if !ok {
		return nil, nil
	}

	return accept(f)
}

// acceptKind records the kind. Only a changed answer resets the flags that
// belong to the old kind, so re-confirming "agent" on the way back does not
// silently withdraw the A2A answer given on the next screen.
func (f *flow) acceptKind() (tea.Cmd, error) {
	if kind := f.choice.value(); kind != f.draft.Type {
		f.draft.Type = kind
		f.draft.A2AEnabled = false
	}

	return nil, nil
}

// acceptDirectory re-reads the project from the directory chosen. This is
// always the first screen, and choosing another directory starts the run over
// from it: the draft is rebuilt the way newFlow built it, because everything
// Detect suggests (name, port, Dockerfile, .env) belonged to the old
// directory. On the way back that also discards the answers given after it,
// the typed name included: they were given for the old tree's draft.
// The env table is dropped for the same reason: built once from the old
// tree, it would otherwise write the old directory's variables into the new
// one's manifest. f.offer stays untouched throughout, so Escape re-poses the
// original question.
func (f *flow) acceptDirectory() (tea.Cmd, error) {
	if chosen := f.choice.value(); chosen != f.detected.Target.Dir {
		f.detected = Detect(wapi.Target{Dir: chosen, Env: f.detected.Target.Env})
		f.envTable = envTable{}

		// A spec file's answers are the file's, not the old directory's, so
		// they are layered again rather than rebuilt from detection.
		if f.prepared {
			f.draft = f.answers.partialApplyTo(f.live.Defaults(), f.detected)
			f.nameGiven = f.draft.Name != ""
		} else {
			f.startFrom(f.answers.draftOrPartial(f.detected))
		}
	}

	// Whether the directory changed or not, this is the first chance to say
	// the file's build cannot be made here; confirm asks again.
	if f.prepared {
		f.failed = f.preparedBuildFailure()
	}

	// A flag-named workload's fetch was deferred to here (see Init): the
	// directory is settled, so the loading view no longer hides a question.
	if f.pendingBind != "" {
		f.loading = "Reading workload " + f.pendingBind + "…"

		return fetchLiveCmd(f.pendingBind), nil
	}

	return nil, nil
}

func (f *flow) acceptA2A() (tea.Cmd, error) {
	f.draft.A2AEnabled = f.choice.value() == "yes"

	return nil, nil
}

// acceptEnv records the table's per-row answers. Names only, commented out,
// so nothing about the deploy changes either way; what the user is settling
// is which keys the file mentions and which of them the credential import
// will later be pointed at.
func (f *flow) acceptEnv() (tea.Cmd, error) {
	f.draft.EnvVars = f.envTable.vars()

	return nil, nil
}

// acceptSource records the image source. Only a changed answer clears the
// fields that belong to the old one: re-confirming the source a bound
// workload already uses must keep its image and its base-image ids.
func (f *flow) acceptSource() (tea.Cmd, error) {
	mode := f.choice.value()

	// Refusing before recording keeps a rejected pick from destroying the
	// answer the screen is about to be shown again with.
	if mode == manifest.BuildModeDockerfile && !f.detected.HasDockerfile {
		return nil, fmt.Errorf("no %s in %s: pick another source or add one", DockerfileName, f.detected.Target.Dir)
	}

	if mode == manifest.BuildModeGenerated && !f.keepsLiveCode() {
		if problem := f.detected.generatedBuild().problem; problem != "" {
			return nil, fmt.Errorf("%s (or pick another source)", problem)
		}
	}

	if mode != f.draft.Build.Mode {
		f.draft.Build = manifest.Build{Mode: mode}
	}

	return nil, nil
}

// liveBuildMode is how the bound workload is built today, "" when the run is
// not bound to one.
func (f flow) liveBuildMode() string {
	if f.live == nil {
		return ""
	}

	return f.live.Defaults().Build.Mode
}

// keepsLiveCode is the one shape that needs no project files: bound to a
// generated build, in an empty directory `up` seeds from the artifact.
func (f flow) keepsLiveCode() bool {
	return f.liveBuildMode() == manifest.BuildModeGenerated && f.detected.SuspectDir()
}

func (f *flow) acceptBinding() (tea.Cmd, error) {
	row := f.picker.selected()
	if row == nil {
		return nil, errors.New("nothing selected")
	}

	item, ok := row.value.(pickedWorkload)
	if !ok {
		return nil, errors.New("nothing selected")
	}

	if item.id == createNewID {
		// Start over rather than carrying the previous pick's name, kind and
		// image forward: "create a new workload" after looking at an existing
		// one must not prefill a copy of it. Starting over means from this
		// run's own flags, not from nothing: a flag the user passed is an
		// answer they gave, and looking at a workload and declining it is not
		// a reason to withdraw it.
		if f.live != nil {
			f.live = nil
			f.startFrom(f.answers.partialDraft(f.detected))
		}

		f.draft.WorkloadID = ""

		return nil, nil
	}

	// Binding is the one answer that costs a round trip: the file has to say
	// everything the running workload says, and only the server knows that.
	f.loading = "Reading " + item.name + "…"

	return fetchLiveCmd(item.id), nil
}

// acceptName records the name, which has to be typed. There is no default:
// the directory is a poor proposal often enough that accepting it by reflex
// would put a name like "src" on a deployed workload, and unlike every other
// screen this answer is not something detection can know.
//
// A headless run does default to the directory, because there is nobody to
// ask and the flags have already said not to prompt.
func (f *flow) acceptName() (tea.Cmd, error) {
	typed := strings.TrimSpace(f.inputs[0].Value())
	if typed == "" {
		return nil, errors.New("a name is required")
	}

	f.draft.Name = typed
	f.nameGiven = true

	return nil, nil
}

func (f *flow) acceptExecEnv() (tea.Cmd, error) {
	row := f.picker.selected()
	if row == nil {
		return nil, errors.New("nothing selected")
	}

	item, ok := row.value.(pickedEnv)
	if !ok {
		return nil, errors.New("nothing selected")
	}

	// Refused on the screen where the pick is made, like a source the files
	// cannot support, rather than after the sync and a build.
	if problem := f.detected.EnvironmentMismatch(
		workload.ExecutionEnvironment{Name: item.name, ProgrammingLanguage: item.language}); problem != "" {
		return nil, errors.New(problem)
	}

	f.draft.Build.ExecutionEnvironmentID = item.id
	f.draft.Build.ExecutionEnvironmentVersionID = item.versionID

	return nil, nil
}

func (f *flow) acceptEntrypoint() (tea.Cmd, error) {
	entrypoint, err := splitCommand(f.inputs[0].Value())
	if err != nil {
		return nil, fmt.Errorf("entrypoint %w", err)
	}

	f.draft.Build.Entrypoint = entrypoint

	return nil, nil
}

func (f *flow) acceptImage() (tea.Cmd, error) {
	image := strings.TrimSpace(f.inputs[0].Value())
	if image == "" {
		return nil, errors.New("an image URI is required")
	}

	f.draft.Build.ImageURI = image

	return nil, nil
}

// acceptReplicas reads the replica count, which is not a question at all for
// a workload that scales itself: its policy decides the number, applyRuntime
// drops any answer given while that policy is active, and the field arrives
// seeded with the zero that says so. Demanding "1 or more" there would trap
// the screen behind a value that could not be used, and taking a number would
// promise something the file will not carry.
func (f flow) acceptReplicas() (int, error) {
	text := strings.TrimSpace(f.field(fieldReplicas))

	if f.autoscaled() {
		if text == "" || text == "0" {
			return 0, nil
		}

		return 0, errors.New("this workload scales itself, so its replica count comes from that policy; leave the field at 0")
	}

	replicas, err := strconv.Atoi(text)
	if err != nil || replicas < 1 {
		return 0, errors.New("replicas must be a whole number, 1 or more")
	}

	return replicas, nil
}

// acceptCPU reads the cores field. ParseFloat takes NaN and Inf, and neither
// of them is <= 0, so a plain positivity check lets both through to a file
// carrying a quantity nothing can schedule.
func (f flow) acceptCPU() (float64, error) {
	cpu, err := strconv.ParseFloat(strings.TrimSpace(f.field(fieldCPU)), 64)
	if err != nil || cpu <= 0 || math.IsNaN(cpu) || math.IsInf(cpu, 0) {
		return 0, errors.New("cpu must be a positive number, such as 0.5 or 2")
	}

	return cpu, nil
}

// autoscaled reports whether the bound workload manages its own replica count.
func (f flow) autoscaled() bool {
	return f.live != nil && f.live.Autoscaled()
}

// acceptSettings validates every field before recording any of them, so a
// screen that is refused leaves the answers exactly as the user left them.
// Fields behind the advanced row are validated too, since a bad --cpu has to
// fail here rather than at write time, and a refusal there opens the row: an
// error naming a field nobody can see is a screen with no way forward.
func (f *flow) acceptSettings() (tea.Cmd, error) {
	port, err := strconv.Atoi(f.field(fieldPort))
	if err != nil {
		return nil, f.reveal(fieldPort, errors.New("the port must be a number"))
	}

	if err := checkPort(port, "port"); err != nil {
		return nil, f.reveal(fieldPort, err)
	}

	path := f.field(fieldHealthPath)
	if err := f.acceptHealthPath(path); err != nil {
		return nil, f.reveal(fieldHealthPath, err)
	}

	replicas, err := f.acceptReplicas()
	if err != nil {
		return nil, f.reveal(fieldReplicas, err)
	}

	cpu, err := f.acceptCPU()
	if err != nil {
		return nil, f.reveal(fieldCPU, err)
	}

	memory := f.field(fieldMemory)
	if !manifest.ValidMemory(memory) {
		return nil, f.reveal(fieldMemory, fmt.Errorf(
			"memory must be a byte count or a 1000-based unit (%s), such as 512MB or 4GB",
			strings.Join(manifest.MemoryUnits(), ", ")))
	}

	memory = manifest.NormalizeMemory(memory)

	// An empty field takes the documented default, the same as the headless
	// path, rather than being the one field on this screen where clearing is
	// fatal.
	importance := orDefault(strings.ToLower(f.field(fieldImportance)), manifest.DefaultImportance)
	if !manifest.ValidImportance(importance) {
		return nil, f.reveal(fieldImportance, fmt.Errorf("importance must be one of %s",
			strings.Join(manifest.ImportanceLevels, ", ")))
	}

	f.draft.Port = port
	f.draft.HealthPath = path
	f.draft.Importance = importance
	f.draft.Runtime = manifest.Runtime{Replicas: replicas, CPU: cpu, Memory: memory}

	return nil, nil
}

// acceptHealthPath holds the probe field to what the file can express. An
// empty path is the answer "no readiness probe", which the file records by
// carrying no probe block at all; a path that is set still has to be one.
//
// The third case is a bound workload whose probe declares no path. That shape
// is preserved rather than rewritten, so a path typed here would be accepted
// and then quietly dropped by the merge. It is refused while the answer can
// still be taken back, and the note beside the field says why.
func (f flow) acceptHealthPath(path string) error {
	if path != "" && !strings.HasPrefix(path, "/") {
		return errors.New("the health path must start with /, or leave it empty to run without a probe")
	}

	if present, readable := f.liveReadinessProbe(); present && !readable && path != "" {
		return fmt.Errorf(
			"%s runs a readiness probe with no path, which is kept as it is rather than rewritten, "+
				"so a path here would not reach the file; clear the field to leave it alone",
			f.probeOwner())
	}

	return nil
}

// reveal puts the cursor on the field a validation error is about, opening the
// advanced row when that is where the field lives. The error is returned
// unchanged so the caller reads as one statement.
func (f *flow) reveal(field int, err error) error {
	if field >= firstAdvancedField {
		f.advancedOpen = true
	}

	f.focus = field
	f.focusCmd = f.applyFocus()

	return err
}

// field is the trimmed contents of one input on the current screen.
func (f flow) field(i int) string {
	return strings.TrimSpace(f.inputs[i].Value())
}

// onEnter starts whatever the screen needs before it can be answered.
func (f *flow) onEnter(at screen) tea.Cmd {
	// Whatever entering the screen did to the cursor rides along with the work
	// the screen starts, since both reach bubbletea through this one return.
	focus := f.takeFocusCmd()

	switch at {
	case screenExecEnv:
		if len(f.execEnvs) > 0 {
			// Already fetched, and enter() has rebuilt the table from it.
			return focus
		}

		f.loading = "Loading base images…"

		return tea.Batch(focus, func() tea.Msg {
			environments, err := listExecEnvsFn(execEnvPickLimit)

			return execEnvsLoadedMsg{environments: environments, err: err}
		})

	case screenConfirm:
		if err := f.render(); err != nil {
			f.failed = err
		}

		return focus

	case screenBinding, screenName, screenKind, screenA2A, screenSource,
		screenEntrypoint, screenImage, screenSettings, screenEnv, screenDirectory:
		// Everything these screens show is already in hand.
		return focus
	}

	return focus
}

// takeFocusCmd hands over the parked cursor-blink command and clears it, so it
// is scheduled once rather than on every later return.
func (f *flow) takeFocusCmd() tea.Cmd {
	cmd := f.focusCmd
	f.focusCmd = nil

	return cmd
}

// render produces the file the confirm screen shows, and for a bound workload
// the diff against what is running: confirming is consenting to change
// something live, so the change is what gets shown.
func (f *flow) render() error {
	// Cleared first: a screen that rendered once and then fails on a later
	// visit must not offer the earlier draft's file as though it were the
	// current answers.
	f.content, f.diff = nil, ""

	if f.live == nil {
		content, err := f.draft.Render()
		if err != nil {
			return err
		}

		f.content = content
		f.diff = ""
		f.buildPreview()

		return nil
	}

	// A prepared spec may leave the artifact unnamed; it takes the workload's
	// name the way a fresh render does. On a copy, so a rename on the way
	// back through the name screen is not stuck with the first derivation.
	live := *f.live
	if f.prepared && live.ArtifactName == "" {
		live.ArtifactName = manifest.ArtifactName(f.draft.Name)
	}

	before, err := live.Render()
	if err != nil {
		return err
	}

	// A name the workload already declares keeps its running value, so it is
	// not one this run adds. Narrowing before Apply rather than leaving it to
	// Apply's own skip is what keeps the summary the command prints equal to
	// what reached the file.
	f.draft.EnvVars = live.NewEnvVars(f.draft.EnvVars)

	applied, err := live.Apply(f.draft)
	if err != nil {
		return err
	}

	content, err := applied.Render()
	if err != nil {
		return err
	}

	if err := f.checkPrepared(content); err != nil {
		return err
	}

	f.content = content
	// A spec file is not running anywhere, so there is nothing to diff it
	// against: the confirm screen shows the file itself.
	if f.bound() {
		f.diff = unifiedDiff(f.live.Name, string(before), string(content))
	}

	f.buildPreview()

	return nil
}

func (f flow) liveLoaded(msg liveLoadedMsg) (tea.Model, tea.Cmd) {
	f.loading = ""

	if msg.err != nil {
		f.failed = msg.err

		// A flag-named workload that cannot be read leaves nothing to ask
		// about: there is no binding screen to fall back to, and continuing
		// would write a from-scratch file under a live workload's id.
		if f.pendingBind != "" {
			f.fatal = msg.err

			return f, tea.Quit
		}

		return f, nil
	}

	live := msg.live

	// The same refusal the headless bind makes, for the same reason: a probe
	// flag this workload cannot honour is an instruction the run would carry
	// out nowhere, and the screen it would go unnoticed on is one the user has
	// to open a drawer to reach. Same flags, same answer, terminal or not.
	if err := f.answers.checkProbeEditable(live); err != nil {
		f.fatal = err

		return f, tea.Quit
	}

	f.live = &live
	// The live spec is the new set of defaults, not the new set of answers:
	// --replicas and --memory were given before the fetch and still stand.
	// Replacing the draft outright would drop every flag the wizard has no
	// screen to re-ask, which is the same layering the headless bind does.
	//
	// This is the one draft rebuild that does not go through startFrom, so
	// nameGiven is left as it stands. A bound workload is already named and
	// never gets asked: branch sends the binding screen past the name while
	// live is set, and firstQuestion sends a flag-named workload there too,
	// so screenName is unreachable and the flag's only reader never runs.
	// Give a bound workload a rename screen and that stops being true; this
	// site then has to start over from the draft like the other two.
	f.draft = f.answers.partialApplyTo(live.Defaults(), f.detected)
	f.pendingBind = ""

	// Only the binding screen has somewhere to go back to; a flag-driven bind
	// starts here.
	if f.at == screenBinding {
		f.history = append(f.history, screenBinding)
	}

	f.at = afterName()
	f.enter(f.at)

	return f, f.takeFocusCmd()
}

func (f flow) execEnvsLoaded(msg execEnvsLoadedMsg) (tea.Model, tea.Cmd) {
	f.loading = ""

	switch {
	case msg.err != nil:
		f.failed = fmt.Errorf("cannot list base images: %w", msg.err)
	case len(msg.environments) == 0:
		f.failed = errors.New("no execution environments are available; go back and pick another image source")
	default:
		f.execEnvs = msg.environments

		// Through enterPicker, not by building the picker here, because the
		// cursor has to go back on the draft's answer and enterPicker is
		// where that is written. Building it directly left the cursor on row
		// 0, and acceptExecEnv records whatever the cursor is on: a run given
		// --execution-environment walked into this screen, pressed Enter, and
		// had its flag quietly replaced by the first row — which, since the
		// live environment is lifted to the top and labelled "· in use",
		// wears the most authoritative label on the list.
		f.enterPicker(screenExecEnv)
	}

	return f, nil
}

func (f flow) edited(msg editedMsg) (tea.Model, tea.Cmd) {
	if msg.err != nil {
		f.failed = msg.err

		return f, nil
	}

	f.content = msg.content
	f.handEdited = true

	// The diff has to be recomputed against what the editor left, not
	// cleared: an empty diff is how the screen says "nothing changes for the
	// running workload", which an edited file has no business claiming.
	if err := f.rediff(); err != nil {
		f.failed = err

		return f, nil
	}

	return f, nil
}

// rediff recomputes what the confirm screen shows against the current bytes,
// which is only meaningful when a live workload is being changed.
func (f *flow) rediff() error {
	if f.bound() {
		before, err := f.live.Render()
		if err != nil {
			return err
		}

		f.diff = unifiedDiff(f.live.Name, string(before), string(f.content))
	}

	f.buildPreview()

	return nil
}

func (f flow) result() ([]byte, manifest.Draft, error) {
	switch {
	case f.fatal != nil:
		return nil, manifest.Draft{}, f.fatal
	case f.cancelled, !f.done:
		return nil, manifest.Draft{}, ErrCancelled
	case len(f.content) == 0:
		// Reachable only if a render failure slipped past the confirm screen;
		// reporting it beats handing back an empty file to be written.
		return nil, manifest.Draft{}, errors.New("nothing to write: the manifest could not be rendered")
	}

	return f.content, f.draft, nil
}

func isFocusKey(msg tea.KeyMsg) bool {
	switch msg.String() {
	case "tab", "shift+tab", "up", "down":
		return true
	}

	return false
}

// moveFocus walks the settings screen's stops: the port, the advanced row, and
// the fields that row reveals while it is open. Only the settings screen has
// more than one thing to move between, which is why this is not reached from
// the other input screens.
func (f *flow) moveFocus(msg tea.KeyMsg) tea.Cmd {
	stops := f.settingsStops()

	// Not found and the first stop are different things, and slices.Index
	// spells both -1 and the sentinel this ring uses the same way. A focus that
	// is not a stop is a broken invariant rather than a reason to move, so it
	// restarts the walk deliberately instead of being clamped into one.
	at := slices.Index(stops, f.focus)
	if at < 0 {
		at = 0
	}

	step := 1
	if msg.String() == "shift+tab" || msg.String() == "up" {
		step = -1
	}

	f.focus = stops[(at+step+len(stops))%len(stops)]

	return f.applyFocus()
}

// toggleAdvanced shows or hides the fields behind the row and puts the cursor
// somewhere that still exists afterwards: on the first revealed field when it
// opens, since reaching them is the point, and back on the port when it closes,
// since the field the cursor was in has just gone.
func (f *flow) toggleAdvanced() tea.Cmd {
	f.advancedOpen = !f.advancedOpen

	if f.advancedOpen {
		f.focus = firstAdvancedField
	} else {
		f.focus = fieldPort
	}

	return f.applyFocus()
}

// settingsStops is the order the cursor visits. The advanced half is built
// from the field order, so a field added behind the row needs no second edit
// here; the visible half is the port and the row, and making a second field
// always-visible does mean editing this literal.
func (f flow) settingsStops() []int {
	stops := []int{fieldPort, advancedStop}

	if !f.advancedOpen {
		return stops
	}

	for field := firstAdvancedField; field < settingsFieldCount; field++ {
		stops = append(stops, field)
	}

	return stops
}

// applyFocus puts the cursor in the focused field, and in none of them when
// the advanced row is what is focused.
//
// The command it returns starts the cursor blinking in the newly focused
// field, and has to reach the caller: dropped, the field keeps a static block
// where the caret should be, which reads as a field that cannot be typed into.
func (f *flow) applyFocus() tea.Cmd {
	var cmd tea.Cmd

	for i := range f.inputs {
		if i == f.focus {
			cmd = f.inputs[i].Focus()

			continue
		}

		f.inputs[i].Blur()
	}

	return cmd
}
