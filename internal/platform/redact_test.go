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

package platform

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func reportWith(envs ...ExecutionEnvironment) Report {
	report := sampleReport()

	report.Sections[SectionExecutionEnvironments] = Section{
		Scope: ScopeCaller, Status: StatusOK, Data: ExecutionEnvironments{Items: envs},
	}

	return report
}

func environmentsOf(t *testing.T, report Report) []ExecutionEnvironment {
	t.Helper()

	envs, ok := report.Sections[SectionExecutionEnvironments].Data.(ExecutionEnvironments)
	require.True(t, ok, "the environments section must carry ExecutionEnvironments")

	return envs.Items
}

func renderExport(t *testing.T, report Report) []byte {
	t.Helper()

	var out bytes.Buffer

	require.NoError(t, RenderExport(&out, report))

	return out.Bytes()
}

func TestRedact_DropsTheInstallAddressAndKeepsTheRelease(t *testing.T) {
	got := Redact(sampleReport())

	assert.Empty(t, got.Server.CanonicalURL)
	assert.Equal(t, "11.12.0", got.Server.Release)
}

func TestRedact_DoesNotChangeTheReportItIsGiven(t *testing.T) {
	report := reportWith(ExecutionEnvironment{
		ID: "env-1", Name: "mine", SourceDockerImageURI: "registry.example.com/apps/python:3.12",
	})

	Redact(report)

	assert.Equal(t, "https://dr.example.com", report.Server.CanonicalURL)
	assert.Equal(t, "ENABLE_X: HTTP 422", report.Sections[SectionEntitlements].Message)

	env := environmentsOf(t, report)[0]

	assert.Equal(t, "mine", env.Name)
	assert.Equal(t, "registry.example.com/apps/python:3.12", env.SourceDockerImageURI)
}

func TestRedact_ReplacesASectionMessageAndKeepsItsStatus(t *testing.T) {
	got := Redact(sampleReport())

	degraded := got.Sections[SectionEntitlements]

	assert.Equal(t, StatusDegraded, degraded.Status)
	assert.Equal(t, Removed, degraded.Message)
}

func TestRedact_KeepsTheHTTPStatusOfARefusedSection(t *testing.T) {
	got := Redact(sampleReport())

	refused := got.Sections[SectionResourceBundles]

	assert.Equal(t, StatusUnavailable, refused.Status)
	assert.Equal(t, 403, refused.HTTPStatus)
	assert.Equal(t, Removed, refused.Message)
}

func TestRedact_LeavesAnEmptyMessageEmpty(t *testing.T) {
	got := Redact(sampleReport())

	assert.Empty(t, got.Sections[SectionSeats].Message)
}

type customerNamed struct{ Owner string }

func (customerNamed) writeText(func(string, ...any)) {}

func (customerNamed) redact() SectionData { return customerNamed{Owner: Removed} }

func TestRedact_ExportsASectionInTheFormItsDataTypeGives(t *testing.T) {
	report := sampleReport()
	report.Sections["future"] = Section{Scope: ScopeCaller, Status: StatusOK, Data: customerNamed{Owner: "acme"}}

	got := Redact(report)

	assert.Equal(t, customerNamed{Owner: Removed}, got.Sections["future"].Data)
}

func TestRedact_ReplacesTheNameOfAnEnvironmentTheInstallDoesNotPublish(t *testing.T) {
	published, unpublished := true, false

	tests := []struct {
		name     string
		isPublic *bool
		want     string
	}{
		{"published to every user", &published, "Python 3.12 Applications Base"},
		{"not published", &unpublished, Removed},
		{"publication not reported", nil, Removed},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := reportWith(ExecutionEnvironment{ID: "env-1", Name: "Python 3.12 Applications Base", IsPublic: tt.isPublic})

			env := environmentsOf(t, Redact(report))[0]

			assert.Equal(t, tt.want, env.Name)
			assert.Equal(t, "env-1", env.ID)
		})
	}
}

func TestRedact_StripsTheRegistryHostFromAnImageAddress(t *testing.T) {
	tests := []struct {
		name string
		uri  string
		want string
	}{
		{"host and port", "registry.example.com:5000/apps/python:3.12", "apps/python:3.12"},
		{"host and digest", "registry.example.com/apps/python@sha256:0123abcd", "apps/python@sha256:0123abcd"},
		{"IPv4 address", "10.1.2.3/apps/python:3.12", "apps/python:3.12"},
		{"IPv4 address and port", "10.1.2.3:5000/apps/python:3.12", "apps/python:3.12"},
		{"IPv6 address and port", "[2001:db8::1]:5000/apps/python:3.12", "apps/python:3.12"},
		{"localhost", "localhost/apps/python:3.12", "apps/python:3.12"},
		{"localhost and port", "localhost:5000/python:3.12", "python:3.12"},
		{"URL scheme", "https://registry.example.com/apps/python:3.12", "apps/python:3.12"},
		{"path on the default registry", "library/python:3.12", "library/python:3.12"},
		{"bare name and tag", "python:3.12", "python:3.12"},
		{"empty", "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			report := reportWith(ExecutionEnvironment{ID: "env-1", SourceDockerImageURI: tt.uri})

			env := environmentsOf(t, Redact(report))[0]

			assert.Equal(t, tt.want, env.SourceDockerImageURI)
		})
	}
}

func TestRedact_LeavesNoAddressOrHostInTheJSON(t *testing.T) {
	report := Report{
		Producer: Producer{Name: "dr", Version: "1.2.3"},
		Server:   Server{Release: "11.12.0", CanonicalURL: "https://dr.corp.example.com"},
		Sections: map[string]Section{
			SectionExecutionEnvironments: {Scope: ScopeCaller, Status: StatusOK, Data: ExecutionEnvironments{Items: []ExecutionEnvironment{
				{ID: "env-1", Name: "alice's build on build-01.corp.example.com", SourceDockerImageURI: "registry.corp.example.com:5000/apps/python:3.12"},
				{ID: "env-2", Name: "node", SourceDockerImageURI: "10.1.2.3/apps/node@sha256:abcd"},
			}}},
			SectionWorkloadAPI: {Scope: ScopeCaller, Status: StatusUnavailable, HTTPStatus: 502, Message: "HTTP 502: upstream billing.corp.example.com at 10.9.8.7 refused"},
			SectionInstall:     {Scope: ScopePlatform, Status: StatusUnavailable, Message: "the install redirected to https://10.5.5.5:8443"},
		},
	}

	raw, err := json.Marshal(Redact(report))
	require.NoError(t, err)

	for _, leaked := range []string{"corp.example.com", "10.1.2.3", "10.9.8.7", "10.5.5.5", "alice"} {
		t.Run(leaked, func(t *testing.T) {
			assert.NotContains(t, string(raw), leaked)
		})
	}
}

func TestRenderExport_MatchesTheSchema(t *testing.T) {
	require.NoError(t, validateJSON(t, compileSchema(t), renderExport(t, sampleReport())))
}

func TestRenderExport_SaysTheFileIsRedacted(t *testing.T) {
	var decoded map[string]any

	require.NoError(t, json.Unmarshal(renderExport(t, sampleReport()), &decoded))

	assert.Equal(t, true, decoded["redacted"])
	assert.EqualValues(t, SchemaVersion, decoded["schemaVersion"])
}

func TestRenderExport_OmitsTheInstallAddress(t *testing.T) {
	assert.NotContains(t, string(renderExport(t, sampleReport())), "dr.example.com")
}

func TestRenderedReport_DoesNotClaimToBeRedacted(t *testing.T) {
	assert.NotContains(t, string(renderJSON(t, sampleReport())), "redacted")
}

func TestSchema_RejectsARedactedFlagThatIsNotABoolean(t *testing.T) {
	raw := strings.Replace(string(renderExport(t, sampleReport())), `"redacted": true`, `"redacted": "yes"`, 1)

	assert.Error(t, validateJSON(t, compileSchema(t), []byte(raw)))
}
