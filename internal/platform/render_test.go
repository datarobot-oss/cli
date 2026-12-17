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
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/datarobot/cli/internal/outputformat"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func renderFixture(t *testing.T, dir string, format outputformat.OutputFormat) string {
	t.Helper()

	newFakeInstall(t, dir)

	report, err := Describe(context.Background())
	require.NoError(t, err)

	var out bytes.Buffer

	require.NoError(t, RenderTo(&out, format, *report))

	return out.String()
}

func TestRenderTo_JSONWrapsTheReportUnderPlatformBesideTheSchemaVersion(t *testing.T) {
	out := renderFixture(t, "sts-11.12.0", outputformat.OutputFormatJSON)

	var decoded map[string]any

	require.NoError(t, json.Unmarshal([]byte(out), &decoded))
	assert.EqualValues(t, SchemaVersion, decoded["schemaVersion"])
	assert.Contains(t, decoded["platform"], "sections")
	assert.NotContains(t, decoded, "sections", "the report sits under the platform key, not beside the version")
	require.NoError(t, validateJSON(t, compileSchema(t), []byte(out)))
}

func TestRenderTo_TextNamesTheInstallAndEverySection(t *testing.T) {
	out := renderFixture(t, "sts-11.12.0", outputformat.OutputFormatText)

	assert.Contains(t, out, "https://dr.example.com")
	assert.Contains(t, out, "11.12.0")

	for _, section := range []string{SectionInstall, SectionSeats, SectionLimits, SectionEntitlements, SectionExecutionEnvironments, SectionResourceBundles, SectionWorkloadAPI, SectionWorkloadShapeLimits} {
		assert.Contains(t, out, section)
	}
}

func TestRenderTo_TextSaysWhenNoSeatIsEnforced(t *testing.T) {
	out := renderFixture(t, "sts-11.12.0", outputformat.OutputFormatText)

	assert.Contains(t, out, "no seat licenses enforced")
}

func TestRenderTo_TextListsEnvironmentsForCustomApplicationsByID(t *testing.T) {
	out := renderFixture(t, "sts-11.12.0", outputformat.OutputFormatText)

	assert.Contains(t, out, "env-python ")
	assert.Contains(t, out, "env-python-unbuilt ")
	assert.NotContains(t, out, "env-model", "an environment without the customApplication use case is not listed")
}

func TestRenderTo_TextShowsHowManyWorkloadsTheCallerCanSee(t *testing.T) {
	out := renderFixture(t, "sts-11.12.0", outputformat.OutputFormatText)

	assert.Contains(t, out, "workloads visible to you: 7")
}

func TestRenderTo_TextListsEachLimitWithItsValue(t *testing.T) {
	out := renderFixture(t, "sts-11.12.0", outputformat.OutputFormatText)

	assert.Contains(t, out, "maxConcurrentWorkloads: 50")
	assert.Contains(t, out, "maxWorkloadReplicas: 3")
}

func TestRenderTo_TextShowsAnOKLimitsSectionWithNoLimits(t *testing.T) {
	report := sampleReport()
	report.Sections[SectionLimits] = Section{Scope: ScopeCaller, Status: StatusOK, Data: Limits{}}

	var out bytes.Buffer

	require.NoError(t, RenderTo(&out, outputformat.OutputFormatText, report))

	assert.Contains(t, out.String(), "limits: ok")
}

func TestRenderTo_TextListsEachEntitlementByNameWithItsState(t *testing.T) {
	report := sampleReport()
	report.Sections[SectionEntitlements] = Section{Scope: ScopeCaller, Status: StatusOK, Data: Entitlements{"ENABLE_B": true, "ENABLE_A": false}}

	var out bytes.Buffer

	require.NoError(t, RenderTo(&out, outputformat.OutputFormatText, report))

	assert.Contains(t, out.String(), "  ENABLE_A: off\n  ENABLE_B: on\n")
}

func TestRenderTo_TextListsTheWorkloadShapeLimits(t *testing.T) {
	containers, credentials := 4, 25
	report := sampleReport()
	report.Sections[SectionWorkloadShapeLimits] = Section{Scope: ScopePlatform, Status: StatusOK, Data: WorkloadShapeLimits{
		MaxContainersPerGroup: &containers, MaxCredentialsPerContainer: &credentials,
	}}

	var out bytes.Buffer

	require.NoError(t, RenderTo(&out, outputformat.OutputFormatText, report))

	assert.Contains(t, out.String(), "max containers per group: 4")
	assert.Contains(t, out.String(), "max credentials per container: 25")
}

func TestRenderTo_TextShowsAWorkloadCredentialLimitOfZero(t *testing.T) {
	zero := 0
	report := sampleReport()
	report.Sections[SectionWorkloadShapeLimits] = Section{Scope: ScopePlatform, Status: StatusOK, Data: WorkloadShapeLimits{MaxCredentialsPerContainer: &zero}}

	var out bytes.Buffer

	require.NoError(t, RenderTo(&out, outputformat.OutputFormatText, report))

	assert.Contains(t, out.String(), "max credentials per container: 0")
	assert.NotContains(t, out.String(), "max containers per group")
}

func TestRenderTo_TextShowsAWorkloadCountOfZero(t *testing.T) {
	zero := 0
	report := sampleReport()
	report.Sections[SectionWorkloadAPI] = Section{Scope: ScopeCaller, Status: StatusOK, Data: WorkloadAPI{TotalCount: &zero}}

	var out bytes.Buffer

	require.NoError(t, RenderTo(&out, outputformat.OutputFormatText, report))

	assert.Contains(t, out.String(), "workloads visible to you: 0")
}

func TestRenderTo_TextGivesTheStatusOfARefusedSectionInItsMessageOnly(t *testing.T) {
	var out bytes.Buffer

	require.NoError(t, RenderTo(&out, outputformat.OutputFormatText, sampleReport()))

	assert.Contains(t, out.String(), "HTTP 403: forbidden")
	assert.NotContains(t, out.String(), "httpStatus")
}

func TestRenderTo_TextLeavesTheWorkloadCountOutWhenTheRouteGaveNone(t *testing.T) {
	report := sampleReport()
	report.Sections[SectionWorkloadAPI] = Section{Scope: ScopeCaller, Status: StatusOK, Data: WorkloadAPI{}}

	var out bytes.Buffer

	require.NoError(t, RenderTo(&out, outputformat.OutputFormatText, report))

	assert.Contains(t, out.String(), "workloadApi: ok")
	assert.NotContains(t, out.String(), "workloads visible")
}

// failsOnce rejects its first write and accepts every later one.
type failsOnce struct{ writes int }

func (w *failsOnce) Write(p []byte) (int, error) {
	w.writes++
	if w.writes == 1 {
		return 0, errors.New("disk full")
	}

	return len(p), nil
}

func TestRenderTo_TextReturnsAWriteErrorEvenWhenLaterWritesSucceed(t *testing.T) {
	err := RenderTo(&failsOnce{}, outputformat.OutputFormatText, sampleReport())

	assert.ErrorContains(t, err, "disk full")
}

func TestRenderTo_TextReturnsNoErrorForAHealthyWriter(t *testing.T) {
	var out bytes.Buffer

	assert.NoError(t, RenderTo(&out, outputformat.OutputFormatText, sampleReport()))
}

func TestRenderTo_TextShowsWhyASectionIsUnavailable(t *testing.T) {
	report := sampleReport()

	var out bytes.Buffer

	require.NoError(t, RenderTo(&out, outputformat.OutputFormatText, report))

	assert.Contains(t, out.String(), "HTTP 403: forbidden")
	assert.Contains(t, out.String(), "ENABLE_X: HTTP 422")
}

// Each field a server controls gets the payload in turn. None of it may reach
// the text a terminal prints.
func TestRenderTo_TextPrintsNoTerminalControlFromAnyServerField(t *testing.T) {
	bundleUnavailable := func(r *Report, message string) {
		r.Sections[SectionResourceBundles] = Section{Scope: ScopeCaller, Status: StatusUnavailable, Message: message}
	}

	fields := map[string]func(r *Report, payload string){
		"canonical URL": func(r *Report, p string) { r.Server.CanonicalURL = p },
		"release":       func(r *Report, p string) { r.Server.Release = p },
		"API version":   func(r *Report, p string) { r.Server.APIVersion = p },
		"default bundle": func(r *Report, p string) {
			r.Sections[SectionInstall] = Section{Scope: ScopePlatform, Status: StatusOK, Data: Install{DefaultAppResourceBundle: p}}
		},
		"seat license": func(r *Report, p string) {
			r.Sections[SectionSeats] = Section{Scope: ScopeCaller, Status: StatusOK, Data: Seats{SeatLicenses: map[string]bool{p: true}}}
		},
		"limit name": func(r *Report, p string) {
			r.Sections[SectionLimits] = Section{Scope: ScopeCaller, Status: StatusOK, Data: Limits{p: 3}}
		},
		"entitlement": func(r *Report, p string) {
			r.Sections[SectionEntitlements] = Section{Scope: ScopeCaller, Status: StatusOK, Data: Entitlements{p: true}}
		},
		"environment ID": func(r *Report, p string) {
			r.Sections[SectionExecutionEnvironments] = Section{Scope: ScopeCaller, Status: StatusOK, Data: ExecutionEnvironments{
				Items: []ExecutionEnvironment{{ID: p, Name: "n", UseCases: []string{customApplication}}},
			}}
		},
		"environment name": func(r *Report, p string) {
			r.Sections[SectionExecutionEnvironments] = Section{Scope: ScopeCaller, Status: StatusOK, Data: ExecutionEnvironments{
				Items: []ExecutionEnvironment{{ID: "e", Name: p, UseCases: []string{customApplication}}},
			}}
		},
		"environment language": func(r *Report, p string) {
			r.Sections[SectionExecutionEnvironments] = Section{Scope: ScopeCaller, Status: StatusOK, Data: ExecutionEnvironments{
				Items: []ExecutionEnvironment{{ID: "e", Name: "n", ProgrammingLanguage: p, UseCases: []string{customApplication}}},
			}}
		},
		"bundle ID": func(r *Report, p string) {
			r.Sections[SectionResourceBundles] = Section{Scope: ScopeCaller, Status: StatusOK, Data: ResourceBundles{
				Items: []ResourceBundle{{ID: p, Name: "n", UseCases: []string{customApplication}}},
			}}
		},
		"bundle name": func(r *Report, p string) {
			r.Sections[SectionResourceBundles] = Section{Scope: ScopeCaller, Status: StatusOK, Data: ResourceBundles{
				Items: []ResourceBundle{{ID: "b", Name: p, UseCases: []string{customApplication}}},
			}}
		},
		"section message": func(r *Report, p string) { bundleUnavailable(r, p) },
	}

	for name, inject := range fields {
		t.Run(name, func(t *testing.T) {
			report := sampleReport()

			inject(&report, terminalPayload)

			var out bytes.Buffer

			require.NoError(t, RenderTo(&out, outputformat.OutputFormatText, report))

			assert.NotContains(t, out.String(), "\x1b")
			assert.NotContains(t, out.String(), "\x07")
			assert.Contains(t, out.String(), "keep", "the text around the payload stays")
		})
	}
}
