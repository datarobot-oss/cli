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
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/workload"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// press sends one key and returns the model it produced, so a test reads as
// the keystrokes a user would make.
func press(t *testing.T, model flow, keys ...string) flow {
	t.Helper()

	for _, key := range keys {
		updated, cmd := model.Update(keyMsg(key))

		next, ok := updated.(flow)
		require.True(t, ok, "the wizard must stay one model")

		model = next

		// Run only the commands the flow is actually waiting on. The other
		// commands a screen returns are the text input's cursor blink, a timer
		// that would make every keystroke in this test take half a second.
		if cmd != nil && model.loading != "" {
			if msg := cmd(); msg != nil {
				updated, _ = model.Update(msg)

				next, ok := updated.(flow)
				require.True(t, ok)

				model = next
			}
		}
	}

	return model
}

func keyMsg(key string) tea.KeyMsg {
	switch key {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case advancedKey:
		return tea.KeyMsg{Type: tea.KeyCtrlO}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	default:
		return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(key)}
	}
}

// typeInto clears the focused field and types value into it.
func typeInto(t *testing.T, model flow, value string) flow {
	t.Helper()

	// The advanced row is a focus stop with no input behind it, so a test that
	// drifts onto it should say that rather than panic on index -1.
	require.GreaterOrEqual(t, model.focus, 0, "no field is focused")

	model.inputs[model.focus].SetValue("")

	for _, r := range value {
		model = press(t, model, string(r))
	}

	return model
}

// pastName answers the name screen and moves on. The screen has no default,
// so every flow that reaches a later screen has to have named the workload.
func pastName(t *testing.T, model flow) flow {
	t.Helper()

	return press(t, typeInto(t, model, "test-app"), "enter")
}

func dockerfileProject(t *testing.T) Detected {
	t.Helper()

	return Detect(wapi.Target{Dir: writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 3000\n")})
}

// generatedProject is dockerfileProject with the pair a generated build is
// made from, so the execution-environment track is open as well.
func generatedProject(t *testing.T) Detected {
	t.Helper()

	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 3000\n")

	return Detect(wapi.Target{Dir: writeGeneratedProject(t, dir)})
}

// With no workloads to bind to there is no binding question, and once the
// workload is named the Dockerfile path is Enter on every remaining screen.
func TestFlow_DockerfileHappyPathIsAllEnterAfterTheName(t *testing.T) {
	model := newFlow(dockerfileProject(t), nil, Answers{})
	require.Equal(t, screenName, model.at)

	model = pastName(t, model)
	assert.Equal(t, screenKind, model.at)

	model = press(t, model, "enter") // service
	assert.Equal(t, screenSource, model.at)

	model = press(t, model, "enter") // build my Dockerfile
	assert.Equal(t, screenSettings, model.at)

	model = press(t, model, "enter") // port and health path
	assert.Equal(t, screenConfirm, model.at)

	require.NoError(t, model.failed)
	assert.Contains(t, string(model.content), "source: provided")
	assert.Contains(t, string(model.content), "port: 3000")
}

// setEditor points the external-editor setting somewhere for one test.
func setEditor(t *testing.T, editor string) {
	t.Helper()
	t.Cleanup(func() { viperx.Set("external-editor", nil) })

	viperx.Set("external-editor", editor)
}

// [e] opens whatever the rest of the CLI opens, which is the external-editor
// setting and not the two environment variables sitting behind it. Reading
// those directly would have made this the one editor in the CLI that a
// configured preference could not reach.
func TestEditorCommand_UsesTheConfiguredEditor(t *testing.T) {
	setEditor(t, "code --wait")

	editor, args := editorCommand()

	assert.Equal(t, "code", editor)
	assert.Equal(t, []string{"--wait"}, args)
}

// An unset setting is what a caller that never ran the root command's
// initialization sees, and it still has to get an editor.
func TestEditorCommand_FallsBackWhenNothingIsConfigured(t *testing.T) {
	setEditor(t, "   ")

	editor, args := editorCommand()

	assert.Equal(t, defaultEditor, editor)
	assert.Nil(t, args)
}

// The settings screen keys four things by field position: the inputs, the
// labels, the notes and the reads in acceptSettings. Sizing the tables by
// settingsFieldCount makes a stray entry a compile error, but an entry left out
// is a zero value that renders as a blank row and explains nothing, so that
// half is checked here.
func TestFlow_EverySettingsFieldIsWiredUp(t *testing.T) {
	model := press(t, pastName(t, newFlow(dockerfileProject(t), nil, Answers{})), "enter", "enter")
	require.Equal(t, screenSettings, model.at)

	require.Len(t, model.inputs, settingsFieldCount, "one input per field, in the order the fields are named")

	for field := range settingsFieldCount {
		assert.NotEmptyf(t, settingsLabels[field], "field %d has no label", field)
		assert.NotEmptyf(t, settingsNotes[field], "field %d has no note", field)
	}

	// Position is the whole coupling, so the labels have to be the ones the
	// reads in acceptSettings expect to find at those positions.
	assert.Equal(t, "Port", settingsLabels[fieldPort])
	assert.Equal(t, "Replicas", settingsLabels[fieldReplicas])
	assert.Equal(t, "Importance", settingsLabels[fieldImportance])
}

func TestFlow_BindingScreenLeadsWhenThereAreWorkloads(t *testing.T) {
	workloads := []workload.Workload{{ID: "68b0", Name: "triage-agent", Status: "running", UpdatedAt: time.Now()}}

	model := newFlow(dockerfileProject(t), workloads, Answers{})
	assert.Equal(t, screenBinding, model.at)

	// The pinned row leads, so Enter means "create a new workload".
	model = press(t, model, "enter")
	assert.Equal(t, screenName, model.at)
	assert.Nil(t, model.live)
}

// Binding downloads the live spec, skips the name question, and opens the
// remaining screens on what the workload already says.
func TestFlow_BindingDownloadsTheLiveSpec(t *testing.T) {
	stubLive(t,
		documentFrom(t, `{"name": "triage-agent", "artifactId": "68a1"}`),
		documentFrom(t, `{"name": "triage-agent-artifact", "type": "agent", "spec": {"a2aEnabled": true,
			"containerGroups": [{"name": "default", "containers": [
				{"name": "primary", "primary": true, "port": 9001, "imageUri": "registry/triage:v3",
				 "readinessProbe": {"path": "/alive", "port": 9001}}]}]}}`))

	workloads := []workload.Workload{{ID: "68b0", Name: "triage-agent", Status: "running", UpdatedAt: time.Now()}}
	model := newFlow(dockerfileProject(t), workloads, Answers{})

	model = press(t, model, "down", "enter")

	require.NoError(t, model.failed)
	require.NotNil(t, model.live)
	assert.Equal(t, screenKind, model.at, "a bound workload skips the name question")
	assert.Equal(t, manifest.TypeAgent, model.draft.Type)
	assert.Equal(t, 9001, model.draft.Port)
	assert.Equal(t, "/alive", model.draft.HealthPath)
	assert.Equal(t, manifest.BuildModeImage, model.draft.Build.Mode)
}

func TestFlow_AgentAsksAboutA2A(t *testing.T) {
	model := newFlow(dockerfileProject(t), nil, Answers{})

	model = pastName(t, model)
	model = press(t, model, "2") // agent
	model = press(t, model, "enter")

	require.Equal(t, screenA2A, model.at)
	assert.False(t, model.draft.A2AEnabled, "off by default")

	model = press(t, model, "2", "enter") // yes
	assert.Equal(t, screenSource, model.at)
	assert.True(t, model.draft.A2AEnabled)
}

// Going back returns the answer that was given, not a blank screen, and
// skipped screens stay skipped in both directions.
func TestFlow_BackNavigation(t *testing.T) {
	model := newFlow(dockerfileProject(t), nil, Answers{})

	model = typeInto(t, model, "chosen-name")
	model = press(t, model, "enter", "enter") // name, kind

	require.Equal(t, screenSource, model.at)

	model = press(t, model, "esc")
	assert.Equal(t, screenKind, model.at)

	model = press(t, model, "esc")
	require.Equal(t, screenName, model.at)
	assert.Equal(t, "chosen-name", model.inputs[0].Value())
}

// esc on the first screen is the same "write nothing" the confirm screen
// offers, rather than a dead end.
func TestFlow_EscOnTheFirstScreenCancels(t *testing.T) {
	model := press(t, newFlow(dockerfileProject(t), nil, Answers{}), "esc")

	assert.True(t, model.cancelled)

	_, _, err := model.result()
	require.ErrorIs(t, err, ErrCancelled)
}

// The name has no default. The placeholder shows the shape of an answer
// without proposing one, because the directory is a poor suggestion often
// enough (src, app, cli) that accepting it by reflex would put that name on a
// deployed workload.
func TestFlow_NameMustBeTyped(t *testing.T) {
	model := newFlow(dockerfileProject(t), nil, Answers{})
	require.Equal(t, screenName, model.at)

	assert.Empty(t, model.inputs[0].Value(), "nothing to delete before typing")
	assert.Equal(t, namePlaceholder, model.inputs[0].Placeholder)
	assert.NotContains(t, model.View(), model.detected.Name,
		"the directory name is not proposed anywhere on the screen")
	assert.NotContains(t, model.View(), "artifact",
		"the derived artifact name is confirm-screen detail, not a hint here")

	// Enter on the empty field asks again rather than choosing for the user.
	empty := press(t, model, "enter")
	assert.Equal(t, screenName, empty.at)
	require.Error(t, empty.failed)
	assert.Contains(t, empty.failed.Error(), "a name is required")

	named := press(t, typeInto(t, model, "chosen"), "enter")
	require.NoError(t, named.failed)
	assert.Equal(t, screenKind, named.at)
	assert.Equal(t, "chosen", named.draft.Name)
}

// A name the user actually gave is a value, and comes back as one.
func TestFlow_TypedNameComesBackAsAValue(t *testing.T) {
	model := newFlow(dockerfileProject(t), nil, Answers{})

	model = typeInto(t, model, "chosen-name")
	model = press(t, model, "enter")
	require.Equal(t, "chosen-name", model.draft.Name)

	model = press(t, model, "esc")
	require.Equal(t, screenName, model.at)
	assert.Equal(t, "chosen-name", model.inputs[0].Value(), "a given answer is shown as one")
}

// Every field on the settings screen holds its own rule, and a refused screen
// leaves the answers as the user left them rather than half-applying them.
func TestFlow_SettingsRules(t *testing.T) {
	// Index into the screen's fields: port, health, replicas, cpu, memory.
	tests := map[string]struct {
		field int
		value string
		want  string
	}{
		"privileged port":    {0, "80", "too low"},
		"port out of range":  {0, "70000", "not a port number"},
		"port not a number":  {0, "http", "must be a number"},
		"relative path":      {1, "health", "must start with /"},
		"zero replicas":      {2, "0", "1 or more"},
		"negative replicas":  {2, "-3", "1 or more"},
		"fractional replica": {2, "1.5", "whole number"},
		"zero cpu":           {3, "0", "positive number"},
		"negative cpu":       {3, "-1", "positive number"},
		"cpu not a number":   {3, "lots", "positive number"},
		"binary memory":      {4, "4Gi", "1000-based unit"},
		"nonsense memory":    {4, "big", "1000-based unit"},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			model := newFlow(dockerfileProject(t), nil, Answers{})
			model = press(t, pastName(t, model), "enter", "enter")
			require.Equal(t, screenSettings, model.at)

			before := model.draft
			model.inputs[test.field].SetValue(test.value)

			model = press(t, model, "enter")

			assert.Equal(t, screenSettings, model.at)
			require.Error(t, model.failed)
			assert.Contains(t, model.failed.Error(), test.want)
			assert.Equal(t, before.Runtime, model.draft.Runtime,
				"a refused screen records nothing")
		})
	}
}

// The sizing fields reach the file, which is the point of asking for them.
func TestFlow_SettingsSizingReachesTheFile(t *testing.T) {
	model := newFlow(dockerfileProject(t), nil, Answers{})
	model = press(t, pastName(t, model), "enter", "enter")
	require.Equal(t, screenSettings, model.at)

	model.inputs[0].SetValue("9000")
	model.inputs[1].SetValue("/ready")
	model.inputs[2].SetValue("3")
	model.inputs[3].SetValue("2")
	model.inputs[4].SetValue("4GB")

	model = press(t, model, "enter")
	require.NoError(t, model.failed)
	require.Equal(t, screenConfirm, model.at)

	written := string(model.content)
	assert.Contains(t, written, "port: 9000")
	assert.Contains(t, written, "path: /ready")
	assert.Contains(t, written, "replicaCount: 3")
	assert.Contains(t, written, "cpu: 2")
	assert.Contains(t, written, "memory: 4GB")
	assert.Contains(t, model.View(), "3 replicas · 2 cpu · 4GB")
}

// Coming back shows the answers given here, not the defaults again.
func TestFlow_SettingsSurviveBackNavigation(t *testing.T) {
	model := newFlow(dockerfileProject(t), nil, Answers{})
	model = press(t, pastName(t, model), "enter", "enter")

	model.inputs[2].SetValue("7")
	model = press(t, model, "enter")
	require.Equal(t, screenConfirm, model.at)

	model = press(t, model, "esc")
	require.Equal(t, screenSettings, model.at)
	assert.Equal(t, "7", model.inputs[2].Value())
}

// Offering to build a Dockerfile that is not there would only fail later, so
// the screen says so now.
func TestFlow_DockerfileSourceNeedsADockerfile(t *testing.T) {
	model := newFlow(Detect(wapi.Target{Dir: t.TempDir()}), nil, Answers{})

	model = press(t, pastName(t, model), "enter") // name, kind
	require.Equal(t, screenSource, model.at)

	model = press(t, model, "1", "enter") // build my Dockerfile

	assert.Equal(t, screenSource, model.at)
	require.Error(t, model.failed)
	assert.Contains(t, model.failed.Error(), "no Dockerfile")
}

// With no Dockerfile the published-image option leads instead.
func TestFlow_PublishedImageLeadsWithoutADockerfile(t *testing.T) {
	model := newFlow(Detect(wapi.Target{Dir: t.TempDir()}), nil, Answers{})

	assert.Equal(t, manifest.BuildModeImage, model.draft.Build.Mode)

	model = press(t, pastName(t, model), "enter") // name, kind
	require.Equal(t, screenSource, model.at)
	assert.Equal(t, manifest.BuildModeImage, model.choice.value())

	model = press(t, model, "enter")
	require.Equal(t, screenImage, model.at)

	model = typeInto(t, model, "registry/team/app:v1")
	model = press(t, model, "enter")

	require.Equal(t, screenSettings, model.at)
	assert.Equal(t, "registry/team/app:v1", model.draft.Build.ImageURI)
}

func TestFlow_GeneratedBuildPicksABaseImage(t *testing.T) {
	original := listExecEnvsFn
	listExecEnvsFn = func(int) ([]workload.ExecutionEnvironment, error) {
		return []workload.ExecutionEnvironment{
			{ID: "68a1", Name: "[DataRobot] Python 3.12", LatestSuccessfulVersion: &workload.EEVersion{ID: "68a2"}},
		}, nil
	}

	t.Cleanup(func() { listExecEnvsFn = original })

	model := newFlow(generatedProject(t), nil, Answers{})

	model = press(t, pastName(t, model), "enter") // name, kind
	model = press(t, model, "2", "enter")         // build from a base image

	require.Equal(t, screenExecEnv, model.at)
	require.NoError(t, model.failed)
	assert.Empty(t, model.loading, "the picker is ready once the list arrives")

	model = press(t, model, "enter")
	require.Equal(t, screenEntrypoint, model.at)
	assert.Equal(t, "68a1", model.draft.Build.ExecutionEnvironmentID)
	assert.Equal(t, "68a2", model.draft.Build.ExecutionEnvironmentVersionID)

	model = typeInto(t, model, `uvicorn app:app --host "0.0.0.0"`)
	model = press(t, model, "enter")

	require.Equal(t, screenSettings, model.at)
	assert.Equal(t, []string{"uvicorn", "app:app", "--host", "0.0.0.0"}, model.draft.Build.Entrypoint)
}

// A project the platform cannot build a generated image from is told so on
// the source screen, where the pick is made, rather than after the sync.
func TestFlow_GeneratedSourceIsRefusedWithoutTheProjectFiles(t *testing.T) {
	model := newFlow(dockerfileProject(t), nil, Answers{})

	model = press(t, pastName(t, model), "enter") // name, kind
	require.Equal(t, screenSource, model.at)
	assert.Contains(t, model.View(), "needs pyproject.toml + uv.lock or package.json + package-lock.json")

	model = press(t, model, "2", "enter") // build from a base image

	assert.Equal(t, screenSource, model.at)
	require.Error(t, model.failed)
	assert.Contains(t, model.failed.Error(), "neither pyproject.toml with uv.lock nor package.json with package-lock.json")
	assert.Contains(t, model.failed.Error(), "or pick another source")
	assert.Equal(t, manifest.BuildModeDockerfile, model.draft.Build.Mode, "a refused pick records nothing")
}

// A pyproject.toml with no uv.lock is accepted on the source screen, with a
// hint rather than a warning: the deploy generates the lock during the sync.
func TestFlow_GeneratedSourceIsAcceptedWhenOnlyTheLockIsMissing(t *testing.T) {
	original := listExecEnvsFn
	listExecEnvsFn = func(int) ([]workload.ExecutionEnvironment, error) {
		return []workload.ExecutionEnvironment{{ID: "68a1", Name: "first", LatestSuccessfulVersion: &workload.EEVersion{ID: "v1"}}}, nil
	}

	t.Cleanup(func() { listExecEnvsFn = original })

	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 3000\n")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pyproject.toml"), []byte("[project]\n"), 0o600))

	model := newFlow(Detect(wapi.Target{Dir: dir}), nil, Answers{})

	model = press(t, pastName(t, model), "enter") // name, kind
	require.Equal(t, screenSource, model.at)
	assert.Contains(t, model.View(), "uv.lock is generated at deploy")
	assert.NotContains(t, model.View(), "needs pyproject.toml")

	model = press(t, model, "2", "enter") // build from a base image
	require.NoError(t, model.failed)
	assert.Equal(t, screenExecEnv, model.at)
}

// Keeping a bound workload's generated build does not need the project files:
// its code lives in the artifact, and up pulls it into an empty directory.
// Refusing here would make the empty-directory bind impossible to finish.
func TestFlow_BoundGeneratedBuildIsKeptWithoutTheProjectFiles(t *testing.T) {
	stubLive(t,
		documentFrom(t, `{"name": "live-agent", "artifactId": "68a1",
			"runtime": {"containerGroups": [{"name": "default", "replicaCount": 1,
				"containers": [{"name": "primary", "resourceAllocation": {"cpu": 1, "memory": "2GB"}}]}]}}`),
		documentFrom(t, `{"name": "live-agent-artifact", "type": "service", "spec": {"containerGroups": [{"name": "default", "containers": [
				{"name": "primary", "primary": true, "port": 8000,
				 "imageBuildConfig": {"dockerfile": {"source": "generated",
				   "entrypoint": ["python", "old.py"],
				   "executionEnvironmentId": "68a1", "executionEnvironmentVersionId": "v1"}}}]}]}}`))

	original := listExecEnvsFn
	listExecEnvsFn = func(int) ([]workload.ExecutionEnvironment, error) {
		return []workload.ExecutionEnvironment{{ID: "68a1", Name: "first", LatestSuccessfulVersion: &workload.EEVersion{ID: "v1"}}}, nil
	}

	t.Cleanup(func() { listExecEnvsFn = original })

	model := newFlow(Detect(wapi.Target{Dir: t.TempDir()}), nil, Answers{WorkloadID: "68b0c1d2e3f4a5b6c7d8e9f0"})

	updated, _ := model.Update(liveLoadedMsg{live: mustFetchLive(t, "68b0c1d2e3f4a5b6c7d8e9f0")})
	model, ok := updated.(flow)
	require.True(t, ok)

	model = press(t, model, "enter") // kind
	require.Equal(t, screenSource, model.at)
	assert.Contains(t, model.View(), "built from the workload's current code")
	assert.NotContains(t, model.View(), "needs pyproject.toml")

	model = press(t, model, "enter") // keep the live build
	require.NoError(t, model.failed)
	assert.Equal(t, screenExecEnv, model.at)
	assert.Equal(t, "68a1", model.draft.Build.ExecutionEnvironmentID, "the live build survives being kept")
}

// The exemption above is for the empty directory only, because that is the
// one shape `up` seeds from the artifact. A directory with files of its own
// is uploaded as it is, so keeping the generated build is judged on them:
// refused when they cannot be built from, hinted at when the deploy fills the
// gap itself.
func TestFlow_BoundGeneratedBuildIsJudgedOnADirectoryWithFiles(t *testing.T) {
	for _, c := range []struct {
		name    string
		file    string
		shows   string
		refused string
	}{
		{"requirements.txt alone cannot be built from", "requirements.txt", "needs pyproject.toml + uv.lock", "or pick another source"},
		{"pyproject.toml alone gets the lock hint", "pyproject.toml", "uv.lock is generated at deploy if uv is installed", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			stubLive(t,
				documentFrom(t, `{"name": "live-agent", "artifactId": "68a1",
					"runtime": {"containerGroups": [{"name": "default", "replicaCount": 1,
						"containers": [{"name": "primary", "resourceAllocation": {"cpu": 1, "memory": "2GB"}}]}]}}`),
				documentFrom(t, `{"name": "live-agent-artifact", "type": "service", "spec": {"containerGroups": [{"name": "default", "containers": [
						{"name": "primary", "primary": true, "port": 8000,
						 "imageBuildConfig": {"dockerfile": {"source": "generated",
						   "entrypoint": ["python", "old.py"],
						   "executionEnvironmentId": "68a1", "executionEnvironmentVersionId": "v1"}}}]}]}}`))

			original := listExecEnvsFn
			listExecEnvsFn = func(int) ([]workload.ExecutionEnvironment, error) {
				return []workload.ExecutionEnvironment{{ID: "68a1", Name: "first", LatestSuccessfulVersion: &workload.EEVersion{ID: "v1"}}}, nil
			}

			t.Cleanup(func() { listExecEnvsFn = original })

			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, c.file), []byte("x\n"), 0o600))

			model := newFlow(Detect(wapi.Target{Dir: dir}), nil, Answers{WorkloadID: "68b0c1d2e3f4a5b6c7d8e9f0"})

			updated, _ := model.Update(liveLoadedMsg{live: mustFetchLive(t, "68b0c1d2e3f4a5b6c7d8e9f0")})
			model, ok := updated.(flow)
			require.True(t, ok)

			model = press(t, model, "enter") // kind
			require.Equal(t, screenSource, model.at)
			assert.Contains(t, model.View(), c.shows)
			assert.NotContains(t, model.View(), "built from the workload's current code",
				"only an empty directory is seeded from the artifact")

			model = press(t, model, "enter") // keep the live build

			if c.refused == "" {
				require.NoError(t, model.failed)
				assert.Equal(t, screenExecEnv, model.at)

				return
			}

			require.Error(t, model.failed)
			assert.Contains(t, model.failed.Error(), c.refused)
			assert.Equal(t, screenSource, model.at)
		})
	}
}

// A base image of another language than the project is refused on the
// picker, where the choice is made, not after the sync and a build.
func TestFlow_GeneratedBuildRefusesABaseImageOfAnotherLanguage(t *testing.T) {
	original := listExecEnvsFn
	listExecEnvsFn = func(int) ([]workload.ExecutionEnvironment, error) {
		return []workload.ExecutionEnvironment{
			{ID: "68a1", Name: "[DataRobot] Python 3.12", ProgrammingLanguage: "python", LatestSuccessfulVersion: &workload.EEVersion{ID: "68a2"}},
			{ID: "68b1", Name: "[DataRobot] NodeJS 24", ProgrammingLanguage: "other", LatestSuccessfulVersion: &workload.EEVersion{ID: "68b2"}},
		}, nil
	}

	t.Cleanup(func() { listExecEnvsFn = original })

	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\n")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte("{}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package-lock.json"), []byte("{}\n"), 0o600))

	model := newFlow(Detect(wapi.Target{Dir: dir}), nil, Answers{})
	model = press(t, pastName(t, model), "enter") // name, kind
	model = press(t, model, "2", "enter")         // build from a base image
	require.Equal(t, screenExecEnv, model.at)

	model = press(t, model, "enter") // the Python image, listed first
	require.Error(t, model.failed)
	assert.Contains(t, model.failed.Error(), "Python 3.12 is labelled python")
	assert.Contains(t, model.failed.Error(), "node project")
	assert.Equal(t, screenExecEnv, model.at, "a refused pick stays on the screen")
	assert.Empty(t, model.draft.Build.ExecutionEnvironmentID)

	model = press(t, model, "down", "enter") // the Node image
	require.NoError(t, model.failed)
	assert.Equal(t, screenEntrypoint, model.at)
	assert.Equal(t, "68b1", model.draft.Build.ExecutionEnvironmentID)
}

// Confirming is the only thing that ends the flow with something to write.
func TestFlow_ConfirmProducesTheManifest(t *testing.T) {
	model := newFlow(dockerfileProject(t), nil, Answers{})
	model = press(t, pastName(t, model), "enter", "enter", "enter")
	require.Equal(t, screenConfirm, model.at)

	model = press(t, model, "enter")
	assert.True(t, model.done)

	content, draft, err := model.result()
	require.NoError(t, err)

	assert.Equal(t, "test-app", draft.Name)
	assert.Contains(t, string(content), "name: "+draft.Name)

	parsed, err := manifest.Parse(content, model.detected.Target.Dir)
	require.NoError(t, err)
	require.NoError(t, parsed.Validate())
}

// A bound workload sees what changes, because confirming is consenting to
// change something that is running.
func TestFlow_ConfirmDiffsABoundWorkload(t *testing.T) {
	stubLive(t,
		documentFrom(t, `{"name": "triage-agent", "artifactId": "68a1"}`),
		documentFrom(t, `{"name": "triage-agent-artifact", "type": "service", "spec": {"containerGroups": [{"name": "default", "containers": [
				{"name": "primary", "primary": true, "port": 9001, "imageUri": "registry/triage:v3",
				 "readinessProbe": {"path": "/alive", "port": 9001}}]}]}}`))

	workloads := []workload.Workload{{ID: "68b0", Name: "triage-agent", Status: "running", UpdatedAt: time.Now()}}
	model := newFlow(dockerfileProject(t), workloads, Answers{})

	model = press(t, model, "down", "enter") // bind
	model = press(t, model, "enter")         // kind, unchanged
	model = press(t, model, "enter")         // image source, unchanged
	require.Equal(t, screenImage, model.at)

	model = press(t, model, "enter") // keep the live image
	require.Equal(t, screenSettings, model.at)

	model.inputs[0].SetValue("9100")
	model = press(t, model, "enter")

	require.Equal(t, screenConfirm, model.at)
	require.NoError(t, model.failed)

	assert.Contains(t, model.diff, "-", "the diff shows what changes")
	assert.Contains(t, model.diff, "9100")
	assert.Contains(t, model.diff, "9001")
	assert.Contains(t, model.View(), "triage-agent")
}

// An unfinished flow produces nothing to write, whichever way it ended.
func TestFlow_ResultWithoutConfirming(t *testing.T) {
	_, _, err := newFlow(dockerfileProject(t), nil, Answers{}).result()
	require.ErrorIs(t, err, ErrCancelled)
}

// Every screen renders its question, its answer and the keys that move.
func TestFlow_ViewRendersEveryScreen(t *testing.T) {
	model := newFlow(dockerfileProject(t), []workload.Workload{{ID: "68b0", Name: "triage", UpdatedAt: time.Now()}}, Answers{})

	for _, at := range []screen{
		screenBinding, screenName, screenKind, screenA2A, screenSource,
		screenEntrypoint, screenImage, screenSettings,
	} {
		model.at = at
		model.enter(at)

		view := model.View()

		assert.NotEmpty(t, model.question(), "screen %d needs a question", at)
		assert.Contains(t, view, "[esc] back", "screen %d must say how to go back", at)
	}
}
