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
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// configured is a project that has been through setup once, with the .env it
// was set up from. The tests then grow that .env and ask what the second run
// makes of it.
func configured(t *testing.T, env string) string {
	t.Helper()

	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, env)

	_, err := Run(headless(dir, Answers{Name: "my-app"}))
	require.NoError(t, err)

	return dir
}

// The whole point of the flag: a variable added to .env after setup reaches
// the manifest, and the run says which one.
func TestImportEnv_AddsWhatTheManifestDoesNotDeclare(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nREGION=eu-west-1\n")

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, ActionUpdated, result.Action)
	assert.Equal(t, 1, result.EnvKeysListed)

	after := readManifest(t, dir)
	assert.Contains(t, after, "REGION")
	assert.Contains(t, after, "eu-west-1")

	// The variable that was already there is untouched, not re-added.
	assert.Equal(t, 1, strings.Count(after, "LOG_LEVEL"))
}

// One flag, both acts, one run: the name .env has and the manifest does not is
// added, and the declared value that moved is rewritten. Splitting these was
// the thing people had to read a table to understand.
func TestSyncEnv_AddsAndUpdatesInOneRun(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=trace\nREGION=eu-west-1\n")

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, ActionUpdated, result.Action)
	assert.Equal(t, 1, result.EnvKeysListed, "the name .env had and the manifest did not")
	assert.Equal(t, 1, result.EnvValuesUpdated, "the declared value that had moved")

	after := readManifest(t, dir)
	assert.Contains(t, after, "trace", ".env wins on a value the manifest already declares")
	assert.NotContains(t, after, "debug")
	assert.Contains(t, after, "eu-west-1")

	// Counted as one act each, not twice: an added name arrives with the value
	// .env holds, so a rewrite of it afterwards would report the same variable
	// under both headings.
	assert.Equal(t, 1, strings.Count(after, "REGION"))
}

// A reconciliation is two-directional: a name .env no longer carries is one
// the manifest loses. This asserted the opposite until the two flags became
// one, and the reversal is why the run shows a table and takes an answer.
func TestSyncEnv_RemovesWhatEnvDropped(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\nREGION=eu-west-1\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nZONE=eu-west-1a\n")

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	require.Equal(t, ActionUpdated, result.Action)
	assert.Equal(t, 1, result.EnvNamesRemoved)

	after := readManifest(t, dir)
	assert.Contains(t, after, "ZONE", "a name .env gained")
	assert.NotContains(t, after, "REGION", "a name .env lost")
}

// A .env that is there and declares nothing is not an instruction to delete
// the environment. A touch, or a secrets step that wrote an empty file before
// a scheduled run passed --yes on its behalf, would otherwise strip every
// variable the manifest carries, with a table nobody was reading as the only
// guard.
func TestSyncEnv_EmptyEnvFileLeavesTheManifestAlone(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	before := readManifest(t, dir)

	writeEnvFile(t, dir, "# nothing yet\n")

	stderr := &bytes.Buffer{}
	opts := syncing(dir, Answers{})
	opts.Stderr = stderr

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Equal(t, ActionUnchanged, result.Action)
	assert.Equal(t, 0, result.EnvNamesRemoved)
	assert.Equal(t, before, readManifest(t, dir), "the file is byte for byte what it was")
	assert.Contains(t, stderr.String(), "declares no variables")
}

// The file belongs to the user. An edit that dropped their comments or
// reordered their keys would be a worse trade than the hand edit it replaces.
func TestImportEnv_PreservesCommentsAndHandTunedKeys(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")

	path := manifest.Path(dir)
	original := readManifest(t, dir)

	// A key the wizard never asks about, and a comment explaining it: exactly
	// what the delete-and-recreate workaround used to lose.
	edited := strings.Replace(original, "runtime:", "# tuned by hand after a load test\nruntime:", 1)
	require.NotEqual(t, original, edited)
	require.NoError(t, os.WriteFile(path, []byte(edited), 0o600))

	writeEnvFile(t, dir, "LOG_LEVEL=debug\nREGION=eu-west-1\n")

	_, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	after := readManifest(t, dir)
	assert.Contains(t, after, "# tuned by hand after a load test")
	assert.Contains(t, after, "REGION")
}

// A dry run promises to change nothing, and that has to include the credential
// store: a secret sent there is not something a preview can take back.
func TestImportEnv_DryRunWritesNothingAndStoresNothing(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	before := readManifest(t, dir)

	writeEnvFile(t, dir, "LOG_LEVEL=debug\nSTRIPE_API_KEY=fixture-not-a-real-key-1a2b3c4d\n")

	stored := credentialStore(t)

	opts := syncing(dir, Answers{})
	opts.DryRun = true

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Equal(t, ActionPlanned, result.Action)
	assert.Equal(t, before, readManifest(t, dir))
	assert.Empty(t, *stored)

	// The preview is the content the real edit would have written.
	assert.Contains(t, string(result.Content), "STRIPE_API_KEY")
}

// A secret goes to the credential store and the manifest gets the reference,
// which is the half of this the user could not do by hand.
func TestImportEnv_StoresSecretsAndReferencesThem(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nSTRIPE_API_KEY=fixture-not-a-real-key-1a2b3c4d\n")

	stored := credentialStore(t)

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, ActionUpdated, result.Action)
	assert.Equal(t, 0, result.EnvSecretsPending)

	require.Len(t, *stored, 1)
	assert.Equal(t, "fixture-not-a-real-key-1a2b3c4d", (*stored)[0].Value)

	after := readManifest(t, dir)
	assert.Contains(t, after, manifest.CredentialShorthandPrefix)
	// The value itself never reaches a file meant to be committed.
	assert.NotContains(t, after, "fixture-not-a-real-key-1a2b3c4d")
}

// A store that cannot be reached leaves the entry visibly unfinished rather
// than dropping the variable, which is what a deploy then refuses by name.
func TestImportEnv_UnreachableStoreLeavesThePlaceholder(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nSTRIPE_API_KEY=fixture-not-a-real-key-1a2b3c4d\n")

	noCredentialStore(t, errors.New("platform unreachable"))

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, 1, result.EnvSecretsPending)
	assert.Contains(t, readManifest(t, dir), manifest.CredentialPlaceholder)
}

// A manifest naming an artifact by id has no container spec of its own, so
// there is nowhere to put the variable. Saying so beats writing a key the
// deploy never reads.
func TestImportEnv_RefusesAManifestWithNoContainerSpec(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\n")
	writeEnvFile(t, dir, "REGION=eu-west-1\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir),
		[]byte("name: by-id\nartifactId: 68b0bbbb0000000000000002\n"), 0o600))

	_, err := Run(syncing(dir, Answers{}))
	require.Error(t, err)

	assert.ErrorIs(t, err, manifest.ErrNoPrimaryContainer)
}

// Without the flag nothing changes, which is the guard the deploy path relies
// on. The drift is still named, because it is invisible until a container
// fails at first use.
func TestRun_ExistingManifestNamesTheEnvDrift(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	before := readManifest(t, dir)

	writeEnvFile(t, dir, "LOG_LEVEL=debug\nREGION=eu-west-1\n")

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Equal(t, ActionUnchanged, result.Action)
	assert.Equal(t, before, readManifest(t, dir))

	assert.Contains(t, stderr.String(), "REGION")
	assert.Contains(t, stderr.String(), "--sync-env")
}

// Values are what the plan output redacts on purpose, and a warning is not the
// place that undoes it.
func TestRun_EnvDriftNoticeNamesNoValues(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nSTRIPE_API_KEY=fixture-not-a-real-key-1a2b3c4d\n")

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.Contains(t, stderr.String(), "STRIPE_API_KEY")
	assert.NotContains(t, stderr.String(), "fixture-not-a-real-key-1a2b3c4d")
}

// The ordinary CI case: no .env, so nothing to compare and nothing to say.
func TestRun_NoEnvFileIsSilent(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	require.NoError(t, os.Remove(filepath.Join(dir, EnvFileName)))

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.NotContains(t, stderr.String(), "--sync-env")
}

// --skip-env says the file is not to be read, and the notice is reading it.
func TestRun_SkipEnvSilencesTheDriftNotice(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nREGION=eu-west-1\n")

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{SkipEnv: true})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.NotContains(t, stderr.String(), "--sync-env")
}

// readManifest is the file as it stands, which is what every assertion here
// is really about.
func readManifest(t *testing.T, dir string) string {
	t.Helper()

	data, err := os.ReadFile(manifest.Path(dir))
	require.NoError(t, err)

	return string(data)
}

// A credential is created on the tenant for good, so a refusal that was
// knowable from the file must come first. Otherwise a failed run leaves a
// secret nothing references, whose name every retry then collides with.
func TestImportEnv_StoresNothingWhenTheManifestCannotTakeIt(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\n")
	writeEnvFile(t, dir, "STRIPE_API_KEY=fixture-not-a-real-key-1a2b3c4d\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir),
		[]byte("name: by-id\nartifactId: 68b0bbbb0000000000000002\n"), 0o600))

	stored := credentialStore(t)

	_, err := Run(syncing(dir, Answers{}))
	require.ErrorIs(t, err, manifest.ErrNoPrimaryContainer)

	assert.Empty(t, *stored)
}

// The variables the run added, so the command can name the ones whose values
// it wrote out in the clear.
func TestImportEnv_ReportsWhatItAddedForDisclosure(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nREGION=eu-west-1\nZONE=eu-west-1a\n")

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	names := make([]string, 0, len(result.Draft.EnvVars))
	for _, v := range result.Draft.EnvVars {
		names = append(names, v.Name)
	}

	assert.Equal(t, []string{"REGION", "ZONE"}, names)
	assert.Equal(t, len(result.Draft.EnvVars), result.EnvKeysListed)
}

// A .env that could not be read is not a .env with nothing new in it, and
// reporting it as success would deploy a container missing its configuration.
func TestImportEnv_RefusesAnUnparseableEnvFile(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nBAD=\"unterminated\n")

	_, err := Run(syncing(dir, Answers{}))
	require.Error(t, err)

	assert.Contains(t, err.Error(), EnvFileName)
}

// The same file, without the flag: the parse failure is named rather than
// passing as "no drift".
func TestRun_ExistingManifestNamesAnUnreadableEnvFile(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nBAD=\"unterminated\n")

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.Contains(t, stderr.String(), "cannot parse")
}

// A placeholder is an entry the CLI wrote and could not finish. The retry
// after the store comes back completes it, where the additive import skipped
// it forever because the name already counted as declared.
func TestSyncEnv_FinishesACredentialAnEarlierRunCouldNotStore(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nSTRIPE_API_KEY=fixture-not-a-real-key-1a2b3c4d\n")

	noCredentialStore(t, errors.New("platform unreachable"))

	first, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)
	require.Equal(t, 1, first.EnvSecretsPending)
	require.Contains(t, readManifest(t, dir), manifest.CredentialPlaceholder)

	// The store is back, and the obvious thing to do is run it again.
	credentialStore(t)

	again, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, ActionUpdated, again.Action)
	assert.NotContains(t, readManifest(t, dir), manifest.CredentialPlaceholder)
}

// The classifier no longer decides whether a variable travels, only what form
// its entry takes, so a value it reads as local-only is carried like any
// other. The table is where that verdict is now overruled, and it is shown
// before anything is written.
func TestSyncEnv_CarriesWhatUsedToBeHeldBack(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nDATABASE_URL=postgres://localhost:5432/dev\n")

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, ActionUpdated, result.Action)
	assert.Contains(t, readManifest(t, dir), "DATABASE_URL")
}

// No .env is not "the manifest already declares everything".
func TestImportEnv_SaysWhenThereIsNoEnvFile(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	require.NoError(t, os.Remove(filepath.Join(dir, EnvFileName)))

	stderr := &bytes.Buffer{}
	opts := syncing(dir, Answers{})
	opts.Stderr = stderr

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Equal(t, ActionUnchanged, result.Action)
	assert.Contains(t, stderr.String(), "nothing to reconcile")
	assert.NotContains(t, stderr.String(), "already declares")
}

// The flag names a file to add to; without one the run stops instead of
// configuring a directory that was supposedly already configured.
func TestImportEnv_RefusesWhenThereIsNoManifest(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\n")
	writeEnvFile(t, dir, "REGION=eu-west-1\n")

	_, err := Run(syncing(dir, Answers{}))
	require.Error(t, err)

	assert.Contains(t, err.Error(), "nothing to reconcile")
	assert.NoFileExists(t, manifest.Path(dir))
}

// Advertising a flag that cannot run on this file would be an errand. The
// notice says what the shape is instead.
func TestRun_DriftNoticeDoesNotAdvertiseAnImportThatWouldRefuse(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\n")
	writeEnvFile(t, dir, "REGION=eu-west-1\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir),
		[]byte("name: by-id\nartifactId: 68b0bbbb0000000000000002\n"), 0o600))

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.Contains(t, stderr.String(), "cannot be added automatically")
	assert.NotContains(t, stderr.String(), "--sync-env")
}

// A JSON run stays quiet because the command hands over no writer at all,
// rather than because each reporter remembers to check. The command test
// covers the wiring; this pins the wizard's half of it.
func TestRun_SilentWithNoWriter(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nREGION=eu-west-1\n")

	opts := headless(dir, Answers{})
	opts.Stderr = nil

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Equal(t, ActionUnchanged, result.Action)
}

// Under JSON there is no stderr to warn on, so a .env that could not be read
// is an error rather than a silence a pipeline would read as "no variables".
func TestRun_UnreadableEnvFileIsFatalUnderJSON(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nBAD=\"unterminated\n")

	opts := headless(dir, Answers{})
	opts.Stderr = nil
	opts.JSONOutput = true

	_, err := Run(opts)
	require.Error(t, err)

	assert.Contains(t, err.Error(), EnvFileName)
}

// Past a handful the names stop being a summary, the way the neighbouring
// listings already decided.
func TestRun_DriftNoticeCapsTheList(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")

	var env strings.Builder

	env.WriteString("LOG_LEVEL=debug\n")

	for i := range 20 {
		fmt.Fprintf(&env, "SETTING_%02d=value\n", i)
	}

	writeEnvFile(t, dir, env.String())

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.Contains(t, stderr.String(), "and 12 more")
	assert.NotContains(t, stderr.String(), "SETTING_19")
}

// syncing is a headless run that asks for the reconciliation: the names the
// manifest does not declare, and the values behind the ones it does.
func syncing(dir string, answers Answers) Options {
	opts := headless(dir, answers)
	opts.SyncEnv = true

	return opts
}

// A literal whose .env value changed is named, and the flag that applies it.
func TestRun_NamesAChangedLiteral(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=trace\n")

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.Contains(t, stderr.String(), "LOG_LEVEL")
	assert.Contains(t, stderr.String(), "--sync-env")
	// Names, never values: neither side of the comparison is printed.
	assert.NotContains(t, stderr.String(), "trace")
}

// A name the manifest is missing is added rather than reported, which is what
// collapsing the two flags bought: the run that reconciles the values also
// carries the names, so there is nothing left to send the reader back for.
func TestSyncEnv_AddsRatherThanNamesWhatIsMissing(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nREGION=eu-west-1\n")

	stderr := &bytes.Buffer{}
	opts := syncing(dir, Answers{})
	opts.Stderr = stderr

	result, err := Run(opts)
	require.NoError(t, err)
	require.Equal(t, 1, result.EnvKeysListed, "the run has to have added something")

	assert.NotContains(t, stderr.String(), "does not declare")
}

// A sync rewrites it, and leaves every other key alone.
func TestUpdateEnv_RewritesAChangedLiteral(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\nREGION=eu-west-1\n")
	writeEnvFile(t, dir, "LOG_LEVEL=trace\nREGION=eu-west-1\n")

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, ActionUpdated, result.Action)
	assert.Equal(t, 1, result.EnvValuesUpdated)

	after := readManifest(t, dir)
	assert.Contains(t, after, "trace")
	assert.NotContains(t, after, "debug")
	assert.Contains(t, after, "eu-west-1")
}

// The reverse of what this used to assert: a name .env does not define is one
// the reconciliation takes out.
func TestSyncEnv_TakesOutNamesEnvDoesNotDefine(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\nREGION=eu-west-1\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\n")

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, ActionUpdated, result.Action)
	assert.NotContains(t, readManifest(t, dir), "eu-west-1")
}

// The case the original report was about: a rotated key reaches the workload,
// through the credential the manifest already points at rather than a new one.
func TestUpdateEnv_RotatesADeclaredSecret(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-before-rotation-a1a1\n")

	stored := credentialStore(t)
	_, err := Run(headless(dir, Answers{Name: "my-app"}))
	require.NoError(t, err)
	require.Len(t, *stored, 1)

	before := readManifest(t, dir)

	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-after-rotation-b2b2\n")

	sent := rotatingStore(t)

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, 1, result.EnvSecretsRotated)

	// Sent to the credential the file already names, so no second credential
	// is created and the manifest does not move.
	require.Len(t, *sent, 1)
	assert.Contains(t, before, (*sent)[0].Name)
	assert.Equal(t, "fixture-key-after-rotation-b2b2", (*sent)[0].Value)
	assert.Equal(t, before, readManifest(t, dir))
	assert.Len(t, *stored, 1)
}

// A secret's stored value is never returned, so the notice has to say it
// cannot be checked rather than let silence read as "that one is fine".
func TestRun_SaysASecretCannotBeCompared(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-before-rotation-a1a1\n")

	credentialStore(t)

	_, err := Run(headless(dir, Answers{Name: "my-app"}))
	require.NoError(t, err)

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err = Run(opts)
	require.NoError(t, err)

	assert.Contains(t, stderr.String(), "LLM_API_KEY")
	assert.Contains(t, stderr.String(), "cannot be compared")
	assert.NotContains(t, stderr.String(), "fixture-key-before-rotation-a1a1")
}

// A rotation that fails leaves the previous value serving, which nothing
// downstream can notice, so it has to be said out loud.
func TestUpdateEnv_NamesAFailedRotation(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-before-rotation-a1a1\n")

	credentialStore(t)

	_, err := Run(headless(dir, Answers{Name: "my-app"}))
	require.NoError(t, err)

	failingRotation(t, errors.New("platform unreachable"))

	stderr := &bytes.Buffer{}
	opts := syncing(dir, Answers{})
	opts.Stderr = stderr

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Equal(t, 0, result.EnvSecretsRotated)
	assert.Contains(t, stderr.String(), "LLM_API_KEY")
	assert.Contains(t, stderr.String(), "keeps the value it has")
}

// A dry run promises to change nothing, and a re-sent secret is not something
// a preview can take back.
func TestUpdateEnv_DryRunSendsNothing(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\nSTRIPE_API_KEY=fixture-not-a-real-key-1a2b3c4d\n")
	before := readManifest(t, dir)

	writeEnvFile(t, dir, "LOG_LEVEL=trace\nSTRIPE_API_KEY=fixture-not-a-real-key-9z8y7x6w\n")

	sent := rotatingStore(t)

	opts := syncing(dir, Answers{})
	opts.DryRun = true

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Equal(t, ActionPlanned, result.Action)
	assert.Equal(t, before, readManifest(t, dir))
	assert.Empty(t, *sent)
}

// Both flags together do both jobs in one run.
func TestEditEnv_BothFlagsAddAndUpdate(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=trace\nREGION=eu-west-1\n")

	opts := syncing(dir, Answers{})
	opts.SyncEnv = true

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Equal(t, ActionUpdated, result.Action)
	assert.Equal(t, 1, result.EnvKeysListed)
	assert.Equal(t, 1, result.EnvValuesUpdated)

	after := readManifest(t, dir)
	assert.Contains(t, after, "trace")
	assert.Contains(t, after, "REGION")
}

// A rotation is a write to the credential store, and the file the reference
// lives in does not move. Calling the run an update would have the command
// report an edit to a manifest that is byte for byte what it was.
func TestUpdateEnv_RotationIsNotAFileEdit(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-before-rotation-a1a1\n")

	credentialStore(t)

	_, err := Run(headless(dir, Answers{Name: "my-app"}))
	require.NoError(t, err)

	before := readManifest(t, dir)

	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-after-rotation-b2b2\n")
	rotatingStore(t)

	stderr := &bytes.Buffer{}
	opts := syncing(dir, Answers{})
	opts.Stderr = stderr

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Equal(t, ActionUnchanged, result.Action)
	assert.Equal(t, 1, result.EnvSecretsRotated)
	assert.Equal(t, before, readManifest(t, dir))

	// The run did something, so the line for a run that found nothing to do
	// must not also appear.
	assert.Contains(t, stderr.String(), "Re-sent 1 secret")
	assert.NotContains(t, stderr.String(), "already gives every variable")
}

// A preview that said nothing about the secrets would leave
// out the only part of it that reaches the tenant.
func TestUpdateEnv_DryRunSaysWhatItWouldReSend(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-before-rotation-a1a1\n")

	credentialStore(t)

	_, err := Run(headless(dir, Answers{Name: "my-app"}))
	require.NoError(t, err)

	before := readManifest(t, dir)

	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-after-rotation-b2b2\n")
	sent := rotatingStore(t)

	stderr := &bytes.Buffer{}
	opts := syncing(dir, Answers{})
	opts.DryRun = true
	opts.Stderr = stderr

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Equal(t, ActionPlanned, result.Action)
	assert.Equal(t, 1, result.EnvSecretsRotated)
	assert.Empty(t, *sent)
	assert.Equal(t, before, readManifest(t, dir))
	assert.Contains(t, stderr.String(), "would be re-sent")
}

// A failed re-send leaves the old value serving, changes no file and stops
// nothing, so a caller reading the result rather than the terminal needs a
// count of its own to tell that run from a clean one.
func TestUpdateEnv_CountsAFailedRotation(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-before-rotation-a1a1\n")

	credentialStore(t)

	_, err := Run(headless(dir, Answers{Name: "my-app"}))
	require.NoError(t, err)

	failingRotation(t, errors.New("platform unreachable"))

	stderr := &bytes.Buffer{}
	opts := syncing(dir, Answers{})
	opts.Stderr = stderr

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Equal(t, 0, result.EnvSecretsRotated)
	assert.Equal(t, 1, result.EnvSecretsNotRotated)

	// The failure has just been named; saying everything already matches in
	// the next breath would contradict it.
	assert.NotContains(t, stderr.String(), "already gives every variable")
}

// A run that found nothing to do says so in one sentence, because one flag
// asked one question. It used to be four, one per combination of two flags.
func TestSyncEnv_NothingToDoSaysSoOnce(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")

	stderr := &bytes.Buffer{}
	opts := syncing(dir, Answers{})
	opts.Stderr = stderr

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Equal(t, ActionUnchanged, result.Action)
	assert.Contains(t, stderr.String(), "already says what .env says")
}

// The values are read by the walk that resolves aliases and applied by the one
// that refuses them, so a file can show its drift and still not take the edit.
// Naming the flag there would send the user on an errand.
func TestRun_ValueDriftNamesTheRefusalNotTheFlag(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LOG_LEVEL=trace\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(sharedEnvManifest), 0o600))

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.Contains(t, stderr.String(), "LOG_LEVEL")
	assert.Contains(t, stderr.String(), "cannot be edited automatically")
	assert.NotContains(t, stderr.String(), "--sync-env")
}

// sharedEnvManifest is a valid manifest whose primary container shares its
// environment with another through an anchor, which is the shape every edit
// here refuses.
const sharedEnvManifest = `name: shared
artifact:
  name: shared-artifact
  type: service
  spec:
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            port: 8080
            imageUri: registry/team/app:v1
            environmentVars: &sharedEnv
              - name: LOG_LEVEL
                value: debug
          - name: sidecar
            imageUri: registry/team/side:v1
            environmentVars: *sharedEnv
runtime:
  containerGroups:
    - name: default
      replicaCount: 1
      containers:
        - name: primary
          resourceAllocation: {cpu: 0.5, memory: 512MB}
        - name: sidecar
          resourceAllocation: {cpu: 0.5, memory: 512MB}
`

// A value the classifier reads as local-only must never reach the tenant. It
// is held back from the file everywhere else, and a credential is the one
// place that holding back cannot be undone.
func TestUpdateEnv_NeverRotatesALocalOnlyValue(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "DATABASE_URL=postgres://user:pw@db.prod.example.com:5432/app\n")

	credentialStore(t)

	_, err := Run(headless(dir, Answers{Name: "my-app"}))
	require.NoError(t, err)
	require.Contains(t, readManifest(t, dir), manifest.CredentialShorthandPrefix)

	// Repointed at the developer's own machine, which the classifier holds back.
	writeEnvFile(t, dir, "DATABASE_URL=postgres://localhost:5432/dev\n")

	sent := rotatingStore(t)

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, 0, result.EnvSecretsRotated)
	assert.Empty(t, *sent)
}

// --skip-env says the file is not to be read, and a rotation reads it.
func TestUpdateEnv_SkipEnvSendsNothing(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-before-rotation-a1a1\n")

	credentialStore(t)

	_, err := Run(headless(dir, Answers{Name: "my-app"}))
	require.NoError(t, err)

	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-after-rotation-b2b2\n")

	sent := rotatingStore(t)

	_, err = Run(syncing(dir, Answers{SkipEnv: true}))
	require.NoError(t, err)

	assert.Empty(t, *sent)
}

// A reference to a field this command does not write points at a credential
// other assets may share, so it is named rather than overwritten.
func TestUpdateEnv_RefusesACredentialFieldItDoesNotWrite(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "DB_PASSWORD=fixture-not-a-real-key-1a2b3c4d\n")

	credentialStore(t)

	_, err := Run(headless(dir, Answers{Name: "my-app"}))
	require.NoError(t, err)

	// Hand-repointed at the password field of a shared credential.
	path := manifest.Path(dir)
	on := readManifest(t, dir)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(on, "/apiToken", "/password", 1)), 0o600))

	sent := rotatingStore(t)

	stderr := &bytes.Buffer{}
	opts := syncing(dir, Answers{})
	opts.Stderr = stderr

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Empty(t, *sent)
	assert.Equal(t, 1, result.EnvSecretsNotRotated)
	assert.Contains(t, stderr.String(), "DB_PASSWORD")
}

// The flag names a file to act on; without one the run stops rather than
// running setup and minting for the whole .env.
func TestUpdateEnv_RefusesWhenThereIsNoManifest(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\n")
	writeEnvFile(t, dir, "STRIPE_API_KEY=fixture-not-a-real-key-1a2b3c4d\n")

	stored := credentialStore(t)

	_, err := Run(syncing(dir, Answers{}))
	require.Error(t, err)

	// The verb is the one that was asked for: a sync told about
	// importing is being answered about a flag it did not pass.
	assert.Contains(t, err.Error(), "nothing to reconcile")
	assert.NoFileExists(t, manifest.Path(dir))
	assert.Empty(t, *stored)
}

// A .env that could not be read is not one with nothing to reconcile.
func TestUpdateEnv_RefusesAnUnparseableEnvFile(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nBAD=\"unterminated\n")

	_, err := Run(syncing(dir, Answers{}))
	require.Error(t, err)

	assert.Contains(t, err.Error(), EnvFileName)
}

// A rotation writes to the credential store, not to the file, so it must not
// report the manifest as edited.
func TestUpdateEnv_RotationAloneIsNotAFileEdit(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-before-rotation-a1a1\n")

	credentialStore(t)

	_, err := Run(headless(dir, Answers{Name: "my-app"}))
	require.NoError(t, err)

	before := readManifest(t, dir)

	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-after-rotation-b2b2\n")
	rotatingStore(t)

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, 1, result.EnvSecretsRotated)
	assert.Equal(t, ActionUnchanged, result.Action)
	assert.Equal(t, before, readManifest(t, dir))
}

// The preview says what it would send, because that is the half of this flag
// that cannot be undone by deleting a file.
func TestUpdateEnv_DryRunCountsWhatItWouldSend(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-before-rotation-a1a1\n")

	credentialStore(t)

	_, err := Run(headless(dir, Answers{Name: "my-app"}))
	require.NoError(t, err)

	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-after-rotation-b2b2\n")

	sent := rotatingStore(t)

	opts := syncing(dir, Answers{})
	opts.DryRun = true

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Equal(t, 1, result.EnvSecretsRotated)
	assert.Empty(t, *sent)
}

// A value that changed enough to change the classifier's verdict used to be
// named as something no flag would apply. A reconciliation applies it, so it
// is drift like any other and gets the same remedy.
func TestRun_NamesAReclassifiedVariableAsDrift(t *testing.T) {
	dir := configured(t, "REGION=eu-west-1\n")
	require.Contains(t, readManifest(t, dir), "eu-west-1")

	writeEnvFile(t, dir, "REGION=fixture-not-a-real-key-1a2b3c4d\n")

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.Contains(t, stderr.String(), "REGION")
	assert.Contains(t, stderr.String(), "--sync-env", "the flag that settles it")
	assert.NotContains(t, stderr.String(), "fixture-not-a-real-key-1a2b3c4d", "names, never values")
}

// A credential id pasted by hand may name one other workloads read, and the
// store is tenant-wide. Overwriting it from a flag about this project's .env
// is the damage the ownership check refuses.
func TestUpdateEnv_RefusesACredentialThisProjectDidNotCreate(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-before-rotation-a1a1\n")

	credentialStore(t)

	_, err := Run(headless(dir, Answers{Name: "my-app"}))
	require.NoError(t, err)

	// Repointed at an id the fake store does not know, the way a user pasting
	// a shared credential's id would leave it.
	path := manifest.Path(dir)
	on := readManifest(t, dir)
	require.NoError(t, os.WriteFile(path,
		[]byte(strings.Replace(on, "66f000000000000000000001", "66f0aaaaaaaaaaaaaaaaaaaa", 1)), 0o600))

	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-after-rotation-b2b2\n")

	sent := rotatingStore(t)

	stderr := &bytes.Buffer{}
	opts := syncing(dir, Answers{})
	opts.Stderr = stderr

	result, err := Run(opts)
	require.NoError(t, err)

	assert.Empty(t, *sent)
	assert.Equal(t, 0, result.EnvSecretsRotated)
	assert.Equal(t, 1, result.EnvSecretsNotRotated)
	assert.Contains(t, stderr.String(), "LLM_API_KEY")
}

// An entry the CLI never finished has no stored value to compare or re-send,
// so the value notice must not offer a flag that skips it.
func TestRun_DoesNotOfferToRotateAPlaceholder(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nSTRIPE_API_KEY=fixture-not-a-real-key-1a2b3c4d\n")

	noCredentialStore(t, errors.New("platform unreachable"))

	_, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)
	require.Contains(t, readManifest(t, dir), manifest.CredentialPlaceholder)

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err = Run(opts)
	require.NoError(t, err)

	// warnEnvHeldBack owns this one; the value notice must not contradict it.
	assert.Contains(t, stderr.String(), manifest.CredentialPlaceholder)
	assert.NotContains(t, stderr.String(), "cannot be compared")
}

// A dry run must not report the state of not having done the work: nothing
// was stored, so every secret still carries a placeholder.
func TestImportEnv_DryRunDoesNotReportPendingSecrets(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nSTRIPE_API_KEY=fixture-not-a-real-key-1a2b3c4d\n")

	credentialStore(t)

	opts := syncing(dir, Answers{})
	opts.DryRun = true

	planned, err := Run(opts)
	require.NoError(t, err)

	actual, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, planned.EnvKeysListed, actual.EnvKeysListed)
	assert.Equal(t, actual.EnvSecretsPending, planned.EnvSecretsPending)
}

// A value the manifest keeps as a mapping cannot be what .env says, because
// .env holds only strings. That used to be reported as something no flag would
// touch; the reconciliation overwrites it, so it is drift with a remedy.
func TestRun_StructuredValueIsReportedAsDrift(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "SETTINGS=plain\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(structuredValueManifest), 0o600))

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.Contains(t, stderr.String(), "SETTINGS")
	assert.Contains(t, stderr.String(), "Apply it with")
}

// .env wins on a value the manifest holds as a mapping, which is the one
// category where winning loses information the file cannot get back. It is a
// row in the table for exactly that reason.
func TestSyncEnv_OverwritesAStructuredValue(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "SETTINGS=plain\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(structuredValueManifest), 0o600))

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, ActionUpdated, result.Action)

	after := readManifest(t, dir)
	assert.Contains(t, after, "value: plain")
	assert.NotContains(t, after, "nested")
}

// A deploy from a subdirectory reads the manifest above it, so a run told
// there is no manifest here has been told something a deploy would contradict.
func TestImportEnv_NamesTheManifestAboveTheDirectory(t *testing.T) {
	root := configured(t, "LOG_LEVEL=debug\n")

	sub := filepath.Join(root, "service")
	require.NoError(t, os.MkdirAll(sub, 0o755))
	writeEnvFile(t, sub, "LOG_LEVEL=debug\nREGION=eu-west-1\n")

	_, err := Run(syncing(sub, Answers{}))
	require.Error(t, err)

	assert.Contains(t, err.Error(), manifest.Path(root))

	// The argument the remedy actually carries, read back out of the message.
	//
	// Not "--dir "+root, which assumed a native separator and no quoting: that
	// holds on POSIX and fails on Windows the moment a temp path carries an
	// 8.3 name like RUNNER~1, which DirFlag quotes. Not DirFlag(root) either,
	// which would only be this message agreeing with the function that built
	// it. How the flag is spelled is settled in TestDirFlag_*; the only thing
	// tolerated here is the quoting, because that is what varies by platform.
	//
	// Compared whole rather than searched for, because the directory that was
	// searched is a child of the one that has the manifest, so a remedy
	// pointing at the wrong one of the two still contains the right one.
	_, remedy, found := strings.Cut(err.Error(), "--dir ")
	require.True(t, found, "the remedy names the flag")

	assert.Equal(t, filepath.ToSlash(root), strings.Trim(remedy, `"`),
		"and points it at the project that has the manifest, not the one that was searched")
}

// A container that inherits its environment through a merge key is serving
// names the edit's walk cannot see, and EnvVarNames answers the empty set for
// exactly that shape. Read as "the manifest declares nothing", the notice
// would name every local-only variable as deliberately omitted and send the
// user off to hand-add one the inherited block may already carry.
func TestRun_DriftNoticeDoesNotGuessAtAnInheritedEnvironment(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\n")
	writeEnvFile(t, dir, "DATABASE_URL=postgres://localhost:5432/dev\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(`name: my-app
x-defaults: &d
  environmentVars:
    - name: DATABASE_URL
      value: postgres://db/prod
artifact:
  name: my-app-artifact
  type: service
  spec:
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            port: 8080
            imageUri: registry/team/app:v1
            <<: *d
`), 0o600))

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.NotContains(t, stderr.String(), "local-only")
	assert.NotContains(t, stderr.String(), "DATABASE_URL")
}

// The count in the refusal is of what .env offers, not of a drift the walk
// cannot measure: saying "N the manifest does not declare" about a file whose
// declarations are unreadable states as fact the one thing that is unknown.
func TestRun_DriftRefusalDoesNotClaimTheManifestDeclaresNothing(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\n")
	writeEnvFile(t, dir, "REGION=eu-west-1\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir),
		[]byte("name: by-id\nartifactId: 68b0bbbb0000000000000002\n"), 0o600))

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.Contains(t, stderr.String(), "cannot be added automatically")
	assert.NotContains(t, stderr.String(), "does not declare")
}

// The notice a command that was asked to do something else prints about these
// two files: the same drifts setup reports, in terms of the caller's own flags
// rather than another command's.
func TestReportEnvDrift_NamesBothDriftsAndTheCallersOwnCommand(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "LOG_LEVEL=trace\nREGION=eu-west-1\n")

	parsed, err := manifest.Load(manifest.Path(dir))
	require.NoError(t, err)

	stderr := &bytes.Buffer{}

	ReportEnvDrift(wapi.Target{Dir: dir}, "dr workload up", stderr, parsed)

	out := stderr.String()

	assert.Contains(t, out, "REGION", "a name .env has and the manifest does not")
	assert.Contains(t, out, "LOG_LEVEL", "a declared value .env no longer agrees with")
	assert.Equal(t, 2, strings.Count(out, "'dr workload up --sync-env'"),
		"one flag reconciles both, so both findings send the reader to the same command")

	assert.NotContains(t, out, "dr workload config", "the caller named its own command")
	assert.NotContains(t, out, "trace", "names, never values")
}

// Nothing to say is said with silence. A caller prints this above its own
// output, where a line meaning "the two files agree" would be noise on every
// run of every project.
func TestReportEnvDrift_SilentWhenTheFilesAgree(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")

	parsed, err := manifest.Load(manifest.Path(dir))
	require.NoError(t, err)

	stderr := &bytes.Buffer{}

	ReportEnvDrift(wapi.Target{Dir: dir}, "dr workload up", stderr, parsed)

	assert.Empty(t, stderr.String())
}

// An empty .env is not drift either: the sync leaves such a file alone, so a
// notice announcing the removals it would make would be advertising something
// the flag is not going to do.
func TestReportEnvDrift_EmptyEnvFileReportsNoRemovals(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\n")
	writeEnvFile(t, dir, "# nothing yet\n")

	parsed, err := manifest.Load(manifest.Path(dir))
	require.NoError(t, err)

	stderr := &bytes.Buffer{}

	ReportEnvDrift(wapi.Target{Dir: dir}, "dr workload up", stderr, parsed)

	assert.Empty(t, stderr.String())
}

// The standing facts stay with the command that is about configuration. None
// of them can be settled by anything the reader of a deploy is about to run,
// so said there each would print on every run for the life of the project, and
// the drift beside them is what gets skipped along with them.
func TestReportEnvDrift_LeavesTheStandingLinesToConfig(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(credentialEnvManifest), 0o600))
	writeEnvFile(t, dir, "LOG_LEVEL=debug\n"+
		// A credential's value, which nothing can compare with .env. It is the
		// one standing fact left now that the classifier withholds nothing.
		"STRIPE_API_KEY=fixture-not-a-real-key-1a2b3c4d\n")

	parsed, err := manifest.Load(manifest.Path(dir))
	require.NoError(t, err)

	setup := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = setup

	_, err = Run(opts)
	require.NoError(t, err)
	require.Contains(t, setup.String(), "cannot be compared",
		"setup says it, and the point of this test is the command that does not")

	notice := &bytes.Buffer{}

	ReportEnvDrift(wapi.Target{Dir: dir}, "dr workload up", notice, parsed)

	assert.Empty(t, notice.String(), "everything that has moved agrees")
}

// A manifest whose environment is shared through a YAML anchor takes neither
// flag. That refusal counts the whole of .env as un-addable, because the walk
// that would read the declared names is the one the shape defeats, so on a
// deploy it would report as missing the names the container already carries
// through the alias, on every run, with nothing that clears it. What has
// actually moved is still said, with the refusal in place of the remedy.
func TestReportEnvDrift_DoesNotCountAllOfEnvAsMissingOnAManifestNoFlagCanEdit(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(sharedEnvManifest), 0o600))
	writeEnvFile(t, dir, "LOG_LEVEL=trace\nREGION=eu-west-1\n")

	parsed, err := manifest.Load(manifest.Path(dir))
	require.NoError(t, err)
	require.Error(t, parsed.CanDeclareEnvVars(), "the fixture has to be a manifest the flags refuse")

	notice := &bytes.Buffer{}

	ReportEnvDrift(wapi.Target{Dir: dir}, "dr workload up", notice, parsed)

	out := notice.String()

	assert.NotContains(t, out, "cannot be added automatically")
	assert.NotContains(t, out, "2 variables", "LOG_LEVEL is declared, through the alias")

	assert.Contains(t, out, "LOG_LEVEL", "a value that really has moved is still drift")
	assert.Contains(t, out, "cannot be edited automatically",
		"and the refusal takes the place of a remedy that would not run")
}

// credentialEnvManifest declares one literal and one credential-backed
// variable, which is the pair a drift notice has to treat differently: one
// value can be compared with .env and the other never can.
const credentialEnvManifest = `name: my-app
artifact:
  name: my-app-artifact
  type: service
  spec:
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            port: 8080
            imageUri: registry/team/app:v1
            environmentVars:
              - name: LOG_LEVEL
                value: debug
              - name: STRIPE_API_KEY
                value: dr-credential:68f0cccc0000000000000003/apiToken
`

// structuredValueManifest declares a variable whose value is a mapping, which
// is a hand edit this CLI reads but will not overwrite.
const structuredValueManifest = `name: structured
artifact:
  name: structured-artifact
  type: service
  spec:
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            port: 8080
            imageUri: registry/team/app:v1
            environmentVars:
              - name: SETTINGS
                value:
                  nested: thing
runtime:
  containerGroups:
    - name: default
      replicaCount: 1
      containers:
        - name: primary
          resourceAllocation: {cpu: 0.5, memory: 512MB}
`

// A value borrowed from an anchor elsewhere in the file is drift the notice
// can read and the edit must not apply: writing that scalar would change every
// other name reading through it. Skipping it in silence was the worse half of
// the choice, because the run then reported a file it had not touched as
// already matching .env.
func TestUpdateEnv_RefusesAValueBorrowedFromAnAnchor(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LOG_LEVEL=trace\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(aliasedValueManifest), 0o600))

	stderr := &bytes.Buffer{}
	opts := syncing(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.ErrorIs(t, err, manifest.ErrSharedEnvVars)

	assert.Equal(t, aliasedValueManifest, readManifest(t, dir))
	assert.NotContains(t, stderr.String(), "already gives every variable")
}

// aliasedValueManifest declares its environment inline, in a block nothing
// else shares, and gives one variable a value borrowed from an anchor the rest
// of the file reads too.
const aliasedValueManifest = `name: aliased
x-defaults: &level debug
artifact:
  name: aliased-artifact
  type: service
  spec:
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            port: 8080
            imageUri: registry/team/app:v1
            environmentVars:
              - name: LOG_LEVEL
                value: *level
runtime:
  containerGroups:
    - name: default
      replicaCount: 1
      containers:
        - name: primary
          resourceAllocation: {cpu: 0.5, memory: 512MB}
`

// The sharpest edge of .env winning on everything: a declared secret whose
// value has been repointed at the developer's own machine is sent to the
// credential store anyway, where it used to be held back. That is the trade
// the single flag makes, and the table is the only thing standing in front of
// it.
func TestSyncEnv_SendsAValueTheClassifierWouldHaveHeldBack(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "DATABASE_URL=postgres://user:pw@db.prod.example.com:5432/app\n")

	credentialStore(t)

	_, err := Run(headless(dir, Answers{Name: "my-app"}))
	require.NoError(t, err)

	// Repointed at the developer's own machine.
	writeEnvFile(t, dir, "DATABASE_URL=postgres://localhost:5432/dev\n")

	rotatingStore(t)

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	// Not rotated: .env now reads the value as local-only, which is a plain
	// value rather than a secret, so the entry stops being a reference at all.
	// The credential is left where it is, and the value it used to hide lands
	// in the manifest in the clear. That is what .env winning on the form as
	// well as the value costs, and it is why the run discloses every literal
	// it wrote.
	assert.Equal(t, ActionUpdated, result.Action)
	assert.Contains(t, readManifest(t, dir), "postgres://localhost:5432/dev")

	written := make([]string, 0, len(result.Draft.EnvVars))
	for _, v := range result.Draft.EnvVars {
		written = append(written, v.Name)
	}

	assert.Contains(t, written, "DATABASE_URL",
		"so the command can name it among the values written in the clear")
}

// Nothing is held back any more, so there is no held-back line to say twice.
// The value travels, and the table is where it was agreed to.
func TestSyncEnv_CarriesALocalOnlyValueRatherThanNamingIt(t *testing.T) {
	dir := configured(t, "LOG_LEVEL=debug\nDATABASE_URL=postgres://localhost:5432/dev\n")

	stderr := &bytes.Buffer{}
	opts := syncing(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.NotContains(t, stderr.String(), "deliberately left out of the manifest")
}

// A container whose environment another one reads through an anchor takes no
// edit here, and a rotation is not one: it writes to the credential store and
// leaves the file byte for byte what it was. Refusing it on the file's account
// left a manifest of that shape no way to re-send a rotated key at all.
func TestUpdateEnv_RotatesThroughASharedEnvironment(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-after-rotation-b2b2\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(sharedEnvSecretManifest), 0o600))

	ownedCredential(t, "shared/LLM_API_KEY")

	sent := rotatingStore(t)

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, ActionUnchanged, result.Action)
	assert.Equal(t, 1, result.EnvSecretsRotated)
	assert.Equal(t, sharedEnvSecretManifest, readManifest(t, dir))

	require.Len(t, *sent, 1)
	assert.Equal(t, "66f000000000000000000001", (*sent)[0].Name)
	assert.Equal(t, "fixture-key-after-rotation-b2b2", (*sent)[0].Value)
}

// Nobody to ask is a refusal, not a pass. Without a terminal and without --yes
// the question the deploy hands over errors, and a rotation through a shared
// block is behind it like every other write to the tenant.
func TestUpdateEnv_NobodyToAskMeansNoRotationThroughASharedEnvironment(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-after-rotation-b2b2\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(sharedEnvSecretManifest), 0o600))

	ownedCredential(t, "shared/LLM_API_KEY")

	sent := rotatingStore(t)

	opts := syncing(dir, Answers{})
	opts.Confirm = func() (bool, error) {
		return false, errors.New("there is nowhere here to ask you about it")
	}

	_, err := Run(opts)
	require.ErrorContains(t, err, "nowhere here to ask")

	assert.Empty(t, *sent, "nothing reached the store")
	assert.Equal(t, sharedEnvSecretManifest, readManifest(t, dir))
}

// The other side of that line: once a literal in the shared block is one .env
// would rewrite, the run is a write into the file after all, and the refusal
// is about exactly that.
func TestUpdateEnv_StillRefusesALiteralInASharedEnvironment(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LOG_LEVEL=trace\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(sharedEnvManifest), 0o600))

	sent := rotatingStore(t)

	// Refused before the question: a table listing the rewrite as an update
	// would be asking for agreement to something the run was never going to do.
	opts := syncing(dir, Answers{})
	opts.Confirm = func() (bool, error) {
		t.Fatal("the rewrite was never going to be taken, so there was nothing to agree to")

		return false, nil
	}

	_, err := Run(opts)
	require.ErrorIs(t, err, manifest.ErrSharedEnvVars)

	assert.Empty(t, *sent)
	assert.Equal(t, sharedEnvManifest, readManifest(t, dir))
}

// A rotation through a shared block is still a write to the tenant, so it is
// still asked about: the re-send is a row of the table whether or not the file
// takes an edit, and a refusal leaves the store as it was.
func TestUpdateEnv_SharedEnvironmentStillAsksBeforeARotation(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-after-rotation-b2b2\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(sharedEnvSecretManifest), 0o600))

	ownedCredential(t, "shared/LLM_API_KEY")

	sent := rotatingStore(t)

	asked := false

	opts := syncing(dir, Answers{})
	opts.Confirm = func() (bool, error) {
		asked = true

		return false, nil
	}

	result, err := Run(opts)
	require.NoError(t, err)

	assert.True(t, asked, "a re-send overwrites a value on the tenant, and is agreed to like every other")
	assert.Equal(t, 0, result.EnvSecretsRotated)
	assert.Empty(t, *sent, "a refusal sends nothing")
	assert.Equal(t, sharedEnvSecretManifest, readManifest(t, dir))
}

// sharedEnvSecretManifest shares its environment the way sharedEnvManifest
// does, and the one variable in the block is a secret: there is no literal
// here for the refusal to be about.
const sharedEnvSecretManifest = `name: shared
artifact:
  name: shared-artifact
  type: service
  spec:
    containerGroups:
      - name: default
        containers:
          - name: primary
            primary: true
            port: 8080
            imageUri: registry/team/app:v1
            environmentVars: &sharedEnv
              - name: LLM_API_KEY
                value: dr-credential:66f000000000000000000001/apiToken
          - name: sidecar
            imageUri: registry/team/side:v1
            environmentVars: *sharedEnv
runtime:
  containerGroups:
    - name: default
      replicaCount: 1
      containers:
        - name: primary
          resourceAllocation: {cpu: 0.5, memory: 512MB}
        - name: sidecar
          resourceAllocation: {cpu: 0.5, memory: 512MB}
`

// A shared environment stops the rewrite, not the rotation, so the notice
// about secrets names the flag rather than the refusal: telling the user this
// manifest cannot be edited would talk them out of the one command that works
// on it.
func TestRun_SecretDriftNamesTheFlagThroughASharedEnvironment(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-after-rotation-b2b2\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(sharedEnvSecretManifest), 0o600))

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.Contains(t, stderr.String(), "LLM_API_KEY")
	assert.Contains(t, stderr.String(), "re-send it with 'dr workload config --sync-env'")
}

// The third thing a shared block can be asked for, after a rewrite and a
// rotation: a name .env carries that the block does not.
//
// It cannot have it. Appending to a node other containers read would add the
// variable to all of them, so the refusal is the same one a rewrite gets. It
// used to pass instead, because only a changed literal counted as a write into
// the file, and the run then went on to report that the manifest "already
// declares every variable in .env that can be added" without ever naming the
// ones it had not added. The reader asked for the two files to agree and was
// told they did.
func TestSyncEnv_RefusesASharedEnvironmentWithNamesToAdd(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LOG_LEVEL=debug\nREGION=eu-west-1\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(sharedEnvManifest), 0o600))

	sent := rotatingStore(t)

	opts := syncing(dir, Answers{})
	opts.Confirm = func() (bool, error) {
		t.Fatal("the add was never going to happen, so there was nothing to agree to")

		return false, nil
	}

	_, err := Run(opts)
	require.ErrorIs(t, err, manifest.ErrSharedEnvVars)

	assert.Empty(t, *sent)
	assert.Equal(t, sharedEnvManifest, readManifest(t, dir))
}

// The line that refusal must not cross. A shared block already carrying every
// name .env has is one a rotation can still go through, because the id it
// sends to is read through the alias and the file is not touched. Reading the
// declared names off the walk that does not resolve aliases would count every
// one of them as missing and refuse this too.
func TestSyncEnv_StillRotatesThroughASharedEnvironmentThatDeclaresEverything(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "LLM_API_KEY=fixture-key-after-rotation-b2b2\n")

	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(sharedEnvSecretManifest), 0o600))

	ownedCredential(t, "shared/LLM_API_KEY")

	sent := rotatingStore(t)

	result, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Equal(t, 1, result.EnvSecretsRotated)
	require.Len(t, *sent, 1)
}

// llmGatewayModel is the agent template's LLM_MODEL. Its entropy scores it as a secret.
const llmGatewayModel = "datarobot/anthropic/claude-sonnet-4-5-20250929"

// declaringLiteral is a project whose manifest holds name as the literal
// declared and whose .env holds it as env.
func declaringLiteral(t *testing.T, name, declared, env string) string {
	t.Helper()

	// Set up under a plain name so setup writes a literal, then swap in ours.
	dir := configured(t, "SLOT=placeholder\n")
	text := strings.Replace(readManifest(t, dir), "name: SLOT", "name: "+name, 1)
	text = strings.Replace(text, "value: placeholder", "value: "+declared, 1)

	require.NoError(t, os.WriteFile(manifest.Path(dir), []byte(text), 0o600))
	require.Contains(t, readManifest(t, dir), "value: "+declared)
	writeEnvFile(t, dir, name+"="+env+"\n")

	return dir
}

// An identical literal in .env and the manifest is not drift, even if it looks random.
func TestRun_SameLiteralTheClassifierCallsSecretIsNotDrift(t *testing.T) {
	require.Equal(t, EnvSecret, ClassifyEnv("LLM_MODEL", llmGatewayModel).Kind, "the premise: entropy convicts it")

	dir := declaringLiteral(t, "LLM_MODEL", llmGatewayModel, llmGatewayModel)

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Stderr = stderr

	_, err := Run(opts)
	require.NoError(t, err)

	assert.NotContains(t, stderr.String(), "LLM_MODEL")
}

// A sync keeps that literal and stores nothing.
func TestSyncEnv_KeepsALiteralTheClassifierCallsSecret(t *testing.T) {
	dir := declaringLiteral(t, "LLM_MODEL", llmGatewayModel, llmGatewayModel)
	before := readManifest(t, dir)
	stored := credentialStore(t)

	_, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Empty(t, *stored)
	assert.Equal(t, before, readManifest(t, dir))
}

// A value that is a secret should still leave the file, even when the manifest
// already holds it as a literal.
func TestSyncEnv_StillMovesAnEvidentSecretOutOfALiteral(t *testing.T) {
	const token = "sk-ant-api03-abcdefghijklmnopqrstuvwxyz"

	dir := declaringLiteral(t, "LLM_SETTING", token, token)
	stored := credentialStore(t)

	_, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Len(t, *stored, 1)

	after := readManifest(t, dir)
	assert.NotContains(t, after, token)
	assert.Contains(t, after, manifest.CredentialShorthandPrefix)
}

// A secret-like name is a verdict of its own, so a literal under it still
// moves to a credential even when .env holds the same value.
func TestSyncEnv_MovesASecretNamedLiteralToACredential(t *testing.T) {
	const password = "hunter2-prod-pw"

	dir := declaringLiteral(t, "DB_PASSWORD", password, password)
	stored := credentialStore(t)

	_, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Len(t, *stored, 1)
	assert.NotContains(t, readManifest(t, dir), password)
}

// Swapping one model for another is a plain value change, not a new secret.
func TestSyncEnv_KeepsAChangedModelNameLiteral(t *testing.T) {
	const otherModel = "datarobot/anthropic/claude-opus-4-1-20250805"

	require.Equal(t, EnvSecret, ClassifyEnv("LLM_MODEL", otherModel).Kind, "the premise: entropy convicts it")

	dir := declaringLiteral(t, "LLM_MODEL", llmGatewayModel, otherModel)
	stored := credentialStore(t)

	_, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Empty(t, *stored)

	after := readManifest(t, dir)
	assert.Contains(t, after, "value: "+otherModel)
	assert.NotContains(t, after, manifest.CredentialShorthandPrefix)
}

// A random value that replaces a plain placeholder is new, so the entropy
// verdict stands and it moves to a credential.
func TestSyncEnv_MovesARandomValueThatReplacedAPlaceholder(t *testing.T) {
	const token = "q8Zt3VxN7bKw2LmR9sYc"

	require.Equal(t, EnvSecret, ClassifyEnv("LLM_SETTING", token).Kind, "the premise: entropy convicts it")

	dir := declaringLiteral(t, "LLM_SETTING", "not-random", token)
	stored := credentialStore(t)

	_, err := Run(syncing(dir, Answers{}))
	require.NoError(t, err)

	assert.Len(t, *stored, 1)
	assert.NotContains(t, readManifest(t, dir), token)
}

// A name declared more than once counts as a literal only when every entry is
// the same literal, so the order of the entries cannot change the verdict.
func TestDeclaredLiterals_NameDeclaredTwice(t *testing.T) {
	const credential = "dr-credential:66f000000000000000000001/apiToken"

	tests := []struct {
		name          string
		first, second string
		want          bool
	}{
		{"literal then credential", llmGatewayModel, credential, false},
		{"credential then literal", credential, llmGatewayModel, false},
		{"two different literals", llmGatewayModel, "other", false},
		{"two equal literals", llmGatewayModel, llmGatewayModel, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Plain values so setup writes two literals, then make them one name.
			dir := configured(t, "FIRST=one\nSECOND=two\n")
			text := readManifest(t, dir)

			for _, r := range [][2]string{
				{"name: FIRST", "name: LLM_MODEL"},
				{"value: one", "value: " + tt.first},
				{"name: SECOND", "name: LLM_MODEL"},
				{"value: two", "value: " + tt.second},
			} {
				require.Contains(t, text, r[0])

				text = strings.Replace(text, r[0], r[1], 1)
			}

			parsed, err := manifest.Parse([]byte(text), dir)
			require.NoError(t, err)

			_, kept := declaredLiterals(parsed)["LLM_MODEL"]
			assert.Equal(t, tt.want, kept)
		})
	}
}

func TestCreate_InAnEnvironmentImportsThatEnvironmentsEnvFile(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "SHARED_ONLY=1\n")
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.staging"), []byte("STAGING_ONLY=2\n"), 0o600))

	opts := headless(dir, Answers{Name: "my-app"})
	opts.Target.Env = "staging"

	_, err := Run(opts)
	require.NoError(t, err)

	data, err := os.ReadFile(manifest.PathFor(dir, "staging"))
	require.NoError(t, err)

	assert.Contains(t, string(data), "STAGING_ONLY")
	assert.NotContains(t, string(data), "SHARED_ONLY")
}

func TestCreate_InAnEnvironmentWithoutItsOwnEnvFileImportsTheSharedOne(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "SHARED_ONLY=1\n")

	opts := headless(dir, Answers{Name: "my-app"})
	opts.Target.Env = "staging"

	_, err := Run(opts)
	require.NoError(t, err)

	data, err := os.ReadFile(manifest.PathFor(dir, "staging"))
	require.NoError(t, err)

	assert.Contains(t, string(data), "SHARED_ONLY")
}

func TestImportEnv_InAnEnvironmentWithoutItsManifestNamesThatFile(t *testing.T) {
	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\n")
	writeEnvFile(t, dir, "REGION=eu-west-1\n")

	opts := syncing(dir, Answers{})
	opts.Target.Env = "staging"

	_, err := Run(opts)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "no .datarobot.staging.yaml in "+dir)
	assert.Contains(t, err.Error(), "Run 'dr workload config --env staging'")
}
