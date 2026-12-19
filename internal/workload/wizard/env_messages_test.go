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
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stagingFile is the manifest `--env staging` reads and writes. A message that
// names the default file instead sends the reader to a file this run never
// opened.
const stagingFile = ".datarobot.staging.yaml"

func stagingOptions(stderr *bytes.Buffer) Options {
	return Options{Target: wapi.Target{Env: "staging"}, Stderr: stderr}
}

func TestManifestFile_NamesTheEnvironmentsFile(t *testing.T) {
	assert.Equal(t, ".datarobot.yaml", Options{}.manifestFile())
	assert.Equal(t, stagingFile, stagingOptions(nil).manifestFile())
	assert.Equal(t, ".datarobot.yaml", Detected{}.manifestFile())
	assert.Equal(t, stagingFile, Detected{Target: wapi.Target{Env: "staging"}}.manifestFile())
}

func TestEnvPlan_NamesTheEnvironmentsFile(t *testing.T) {
	credentialStore(t)

	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "GREETING=hello\n")

	first := headless(dir, Answers{Name: "my-app"})
	first.Target.Env = "staging"
	_, err := Run(first)
	require.NoError(t, err)

	writeEnvFile(t, dir, "GREETING=hello there\nREGION=eu-west-1\n")

	shown := &bytes.Buffer{}
	opts := asking(dir, false, shown)
	opts.Target.Env = "staging"
	_, err = Run(opts)
	require.NoError(t, err)

	assert.Contains(t, shown.String(), "written into "+stagingFile+" as a literal", "REGION is new")
	assert.Contains(t, shown.String(), "its entry in "+stagingFile+" is rewritten to match .env", "GREETING moved")
	assert.NotContains(t, shown.String(), ".datarobot.yaml")
}

func TestDriftNotice_NamesTheEnvironmentsFile(t *testing.T) {
	credentialStore(t)

	dir := writeDockerfile(t, t.TempDir(), "FROM scratch\nEXPOSE 8080\n")
	writeEnvFile(t, dir, "GREETING=hello\nOLD=gone\n")

	first := headless(dir, Answers{Name: "my-app"})
	first.Target.Env = "staging"
	_, err := Run(first)
	require.NoError(t, err)

	writeEnvFile(t, dir, "GREETING=hello\n")

	stderr := &bytes.Buffer{}
	opts := headless(dir, Answers{})
	opts.Target.Env = "staging"
	opts.Stderr = stderr
	_, err = Run(opts)
	require.NoError(t, err)

	assert.Contains(t, stderr.String(), stagingFile+" declares 1 variable")
	assert.NotContains(t, stderr.String(), ".datarobot.yaml")
}

func TestResendRow_NamesTheFileItLeavesAlone(t *testing.T) {
	row := resendRow("API_TOKEN", stagingFile)

	assert.Contains(t, row.detail, "the credential store; "+stagingFile+" is not changed")
}

func TestTakenReason_NamesTheFileToEdit(t *testing.T) {
	notFound := takenReason("my-app/API_TOKEN", nil, false, "'dr workload up --sync-env'", stagingFile)
	found := takenReason("my-app/API_TOKEN", apiTokenCredential(), true, "'dr workload up --sync-env'", stagingFile)

	assert.Contains(t, notFound, "and put it in "+stagingFile+", or deploy")
	assert.Contains(t, found, "/apiToken in "+stagingFile+".")
}

func TestReportImport_NamesTheFileItWrote(t *testing.T) {
	var out bytes.Buffer

	reportImport(&out, Import{
		Stored: []string{"API_TOKEN"},
		Failed: []ImportFailure{{Name: "DB_PASSWORD", Reason: "store unreachable"}},
	}, stagingFile, func(string) bool { return true })

	assert.Contains(t, out.String(), "all in "+stagingFile+")")
	assert.Contains(t, out.String(), stagingFile+" keeps "+manifest.CredentialPlaceholder+" for it")
	assert.NotContains(t, out.String(), ".datarobot.yaml")
}

func TestUnstoredOutcome_NamesTheFileItLeaves(t *testing.T) {
	assert.Contains(t, unstoredOutcome(false, stagingFile), stagingFile+" keeps the entry it already had")
}

func TestWarnUnreadEnvFile_NamesTheFileToEditByHand(t *testing.T) {
	var out bytes.Buffer

	warnUnreadEnvFile(&out, Detected{Target: wapi.Target{Env: "staging"}, EnvErr: errors.New("line 2 is malformed")})

	assert.Contains(t, out.String(), "add the variables to "+stagingFile+" by hand")
}

func TestWarnEnvFile_NamesTheFileThatDeploys(t *testing.T) {
	var out bytes.Buffer

	opts := stagingOptions(&out)
	opts.DriftOnly = true
	opts.warnEnvFile(Detected{EnvErr: errors.New("line 2 is malformed")})

	assert.Contains(t, out.String(), stagingFile+" is what deploys")
}

func TestWarnSecretLiterals_NamesTheFileToEdit(t *testing.T) {
	var artifactDoc map[string]any

	value := "sk-ant-" + strings.Repeat("a", 24)

	require.NoError(t, json.Unmarshal([]byte(`{"name": "a", "spec": {"containerGroups": [{"name": "default",
		"containers": [{"name": "primary", "primary": true, "port": 8080, "imageUri": "nginx:latest",
		"environmentVars": [{"name": "TOKEN", "value": "`+value+`"}]}]}]}}`), &artifactDoc))

	live, err := manifest.NewLive("68b0", map[string]any{"name": "a"}, artifactDoc)
	require.NoError(t, err)

	var out bytes.Buffer

	WarnSecretLiterals(&out, live, stagingFile, "a", "the manifest")

	assert.Contains(t, out.String(), "Replace the value in "+stagingFile+" with a")
}

func TestConfirmScreen_NamesTheFileItWrites(t *testing.T) {
	dir := t.TempDir()

	f := flow{at: screenConfirm, detected: Detected{Target: wapi.Target{Dir: dir, Env: "staging"}}}

	assert.Equal(t, "Ready to write "+stagingFile, f.question())
	assert.Contains(t, f.confirmNote(), "Writing to "+filepath.Join(dir, stagingFile))

	def := flow{at: screenConfirm, detected: Detected{Target: wapi.Target{Dir: dir}}}

	assert.Equal(t, "Ready to write .datarobot.yaml", def.question())
	assert.Contains(t, def.confirmNote(), "Writing to "+filepath.Join(dir, ".datarobot.yaml"))
}
