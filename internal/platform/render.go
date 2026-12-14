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
	"fmt"
	"io"
	"slices"
	"sort"

	"github.com/datarobot/cli/internal/outputformat"
)

// customApplication is the use case that marks an environment or a resource
// bundle as valid for a Custom Application.
const customApplication = "customApplication"

// sectionOrder is the order the text view lists sections in.
var sectionOrder = []string{
	SectionInstall,
	SectionSeats,
	SectionLimits,
	SectionEntitlements,
	SectionExecutionEnvironments,
	SectionResourceBundles,
	SectionWorkloadAPI,
	SectionWorkloadShapeLimits,
}

// jsonEnvelopeKey is the top-level key the report sits under in JSON output.
const jsonEnvelopeKey = "platform"

// RenderTo writes the report to w. JSON is the contract in docs/schemas: the
// report under "platform", beside the schema version. Text is a summary for a
// person.
func RenderTo(w io.Writer, format outputformat.OutputFormat, report Report) error {
	if format == outputformat.OutputFormatJSON {
		return outputformat.PrintJSONEnvelopeWithMeta(w, jsonEnvelopeKey, report,
			map[string]any{"schemaVersion": SchemaVersion})
	}

	return renderText(w, report)
}

// RenderExport writes the redacted report to w as JSON, marked "redacted" beside
// the schema version. It redacts here, so no export is written from a report
// that was not.
func RenderExport(w io.Writer, report Report) error {
	return outputformat.PrintJSONEnvelopeWithMeta(w, jsonEnvelopeKey, Redact(report),
		map[string]any{"schemaVersion": SchemaVersion, "redacted": true})
}

func renderText(w io.Writer, report Report) error {
	var err error

	// say keeps the first write error, so a later write that succeeds does not hide it.
	say := func(format string, args ...any) {
		if err != nil {
			return
		}

		_, err = fmt.Fprintf(w, format+"\n", cleanArgs(args)...)
	}

	say("Install   %s", orUnknown(report.Server.CanonicalURL))
	say("Release   %s (API %s)", orUnknown(report.Server.Release), orUnknown(report.Server.APIVersion))

	for _, name := range sectionOrder {
		section, ok := report.Sections[name]
		if !ok {
			continue
		}

		say("")
		say("%s: %s", name, section.Status)

		if section.Message != "" {
			say("  %s", section.Message)
		}

		renderData(say, section.Data)
	}

	return err
}

// cleanArgs cleans every string among a line's arguments, so no field the
// install supplied reaches the terminal as it came.
func cleanArgs(args []any) []any {
	out := make([]any, len(args))

	for i, arg := range args {
		if s, ok := arg.(string); ok {
			arg = clean(s)
		}

		out[i] = arg
	}

	return out
}

func renderData(say func(string, ...any), data any) {
	switch d := data.(type) {
	case Install:
		renderInstall(say, d)
	case Seats:
		renderSeats(say, d)
	case Limits:
		renderLimits(say, d)
	case map[string]bool:
		for _, name := range sortedKeys(d) {
			say("  %s: %s", name, onOff(d[name]))
		}
	case ExecutionEnvironments:
		renderEnvironments(say, d)
	case ResourceBundles:
		renderBundles(say, d)
	case WorkloadAPI:
		renderWorkloadAPI(say, d)
	case WorkloadShapeLimits:
		renderWorkloadShapeLimits(say, d)
	}
}

func renderInstall(say func(string, ...any), install Install) {
	if install.IsEnterprise != nil {
		say("  enterprise install: %s", yesNo(*install.IsEnterprise))
	}

	if install.DefaultAppResourceBundle != "" {
		say("  default app resource bundle: %s", install.DefaultAppResourceBundle)
	}
}

func renderSeats(say func(string, ...any), seats Seats) {
	if len(seats.SeatLicenses) == 0 {
		say("  no seat licenses enforced")
	}

	for _, name := range sortedKeys(seats.SeatLicenses) {
		say("  %s: %s", name, yesNo(seats.SeatLicenses[name]))
	}
}

func renderLimits(say func(string, ...any), limits Limits) {
	for _, name := range sortedKeys(limits) {
		say("  %s: %d", name, limits[name])
	}
}

func renderEnvironments(say func(string, ...any), envs ExecutionEnvironments) {
	var usable []ExecutionEnvironment

	for _, env := range envs.Items {
		if slices.Contains(env.UseCases, customApplication) {
			usable = append(usable, env)
		}
	}

	say("  %d of %d can run custom applications", len(usable), len(envs.Items))

	for _, env := range usable {
		built := "not built"
		if env.HasSuccessfulVersion {
			built = "built"
		}

		say("  %s  %s  %s  %s", env.ID, orUnknown(env.ProgrammingLanguage), built, env.Name)
	}
}

func renderBundles(say func(string, ...any), bundles ResourceBundles) {
	var usable []ResourceBundle

	for _, bundle := range bundles.Items {
		if slices.Contains(bundle.UseCases, customApplication) {
			usable = append(usable, bundle)
		}
	}

	say("  %d of %d can run custom applications", len(usable), len(bundles.Items))

	for _, bundle := range usable {
		say("  %s  %s  %.4g GiB", bundle.ID, bundle.Name, float64(bundle.MemoryBytes)/(1<<30))
	}
}

func renderWorkloadAPI(say func(string, ...any), api WorkloadAPI) {
	if api.TotalCount != nil {
		say("  workloads visible to you: %d", *api.TotalCount)
	}
}

func renderWorkloadShapeLimits(say func(string, ...any), limits WorkloadShapeLimits) {
	if limits.MaxContainersPerGroup != nil {
		say("  max containers per group: %d", *limits.MaxContainersPerGroup)
	}

	if limits.MaxCredentialsPerContainer != nil {
		say("  max credentials per container: %d", *limits.MaxCredentialsPerContainer)
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}

	sort.Strings(keys)

	return keys
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}

	return s
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}

	return "no"
}

func onOff(b bool) string {
	if b {
		return "on"
	}

	return "off"
}
