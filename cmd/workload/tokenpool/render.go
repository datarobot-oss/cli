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

package tokenpool

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/table"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/datarobot/cli/internal/workload"
	"github.com/datarobot/cli/tui"
)

// poolKey is the one key of the JSON document every leaf prints.
const poolKey = "tokenPool"

// poolOutput is the stable JSON shape, and what the text renderer reads. The
// two governance fields are the runtime's own, under the API's names.
type poolOutput struct {
	WorkloadID              string                            `json:"workloadId"`
	Status                  string                            `json:"status,omitempty"`
	TokenGovernance         *workload.TokenGovernance         `json:"tokenGovernance"`
	ResolvedTokenGovernance *workload.ResolvedTokenGovernance `json:"resolvedTokenGovernance"`
	Replacement             *workload.Replacement             `json:"replacement"`
}

// renderSettings prints the token governance of a settings read. status is
// empty for a plain read, or what a wait settled on.
func renderSettings(w io.Writer, format outputformat.OutputFormat, workloadID, status string,
	settings *workload.WorkloadSettings, replacement *workload.Replacement,
) error {
	governance, err := settings.TokenGovernance()
	if err != nil {
		return err
	}

	return render(w, format, poolOutput{
		WorkloadID:              workloadID,
		Status:                  status,
		TokenGovernance:         governance.TokenGovernance,
		ResolvedTokenGovernance: governance.ResolvedTokenGovernance,
		Replacement:             replacement,
	})
}

// renderRequested prints a change the platform accepted: what was sent and
// the replacement carrying it.
func renderRequested(w io.Writer, format outputformat.OutputFormat, workloadID string, spec workload.TokenGovernance,
	started *workload.Replacement,
) error {
	return render(w, format, poolOutput{
		WorkloadID:      workloadID,
		Status:          "requested",
		TokenGovernance: &spec,
		Replacement:     started,
	})
}

func render(w io.Writer, format outputformat.OutputFormat, out poolOutput) error {
	if format == outputformat.OutputFormatJSON {
		return outputformat.PrintJSONEnvelope(w, poolKey, out)
	}

	switch out.Status {
	case "requested":
		fmt.Fprintf(w, "Token governance change requested for workload %s%s\n", out.WorkloadID, replacementSuffix(out.Replacement))
	case "applied":
		fmt.Fprintf(w, "Token governance applied; workload %s is running with it%s.\n", out.WorkloadID,
			replacementSuffix(out.Replacement))
	case "unconfirmed":
		fmt.Fprintf(w, "Workload %s is running, and this is its token governance now; the platform reported no "+
			"final status for the replacement%s. Compare it with what you sent.\n", out.WorkloadID,
			replacementSuffix(out.Replacement))
	}

	if out.TokenGovernance == nil && out.ResolvedTokenGovernance == nil {
		fmt.Fprintln(w, "Workload "+out.WorkloadID+" has no token governance.")
	} else {
		fields(w, governanceRows(out))
	}

	if out.Status == "" {
		printReplacementLine(w, out.Replacement)
	}

	return nil
}

func replacementSuffix(r *workload.Replacement) string {
	if r == nil || r.ID == "" {
		return ""
	}

	return " (replacement " + r.ID + ")"
}

// governanceRows labels each field with its path in the runtime.
func governanceRows(out poolOutput) [][2]string {
	var rows [][2]string

	add := func(label string, v any) { rows = append(rows, [2]string{label, valueCell(v)}) }

	if g := out.TokenGovernance; g != nil {
		const p = "tokenGovernance."

		add(p+"enabled", strconv.FormatBool(g.Enabled))

		if g.OptimizeFor != nil {
			add(p+"optimizeFor", g.OptimizeFor)
		}

		if l := g.Limits; l != nil {
			const lp = p + "limits."

			add(lp+"maxTokensPer1Minute", l.MaxTokensPer1Minute)
			add(lp+"maxRequestsPer1Minute", l.MaxRequestsPer1Minute)
			add(lp+"maxTokensPer1Day", l.MaxTokensPer1Day)
			add(lp+"maxRequestsPer1Day", l.MaxRequestsPer1Day)
			add(lp+"maxRequestsInFlight", l.MaxRequestsInFlight)
		}
	}

	if r := out.ResolvedTokenGovernance; r != nil {
		const p = "resolvedTokenGovernance."

		add(p+"state", r.State)
		add(p+"maxTokensPer1Minute", r.MaxTokensPer1Minute)
		add(p+"maxRequestsPer1Minute", r.MaxRequestsPer1Minute)
		add(p+"maxRequestsInFlight", r.MaxRequestsInFlight)
		add(p+"saturationFound", r.SaturationFound)

		if r.Reason != nil {
			add(p+"reason", r.Reason)
		}

		add(p+"startedAt", r.StartedAt)
		add(p+"finishedAt", r.FinishedAt)
	}

	return rows
}

// printReplacementLine says what the settings route reported about a change
// in progress, if anything.
func printReplacementLine(w io.Writer, r *workload.Replacement) {
	if r == nil {
		return
	}

	if workload.IsTerminalReplacementStatus(r.Status) {
		fmt.Fprintf(w, "Last settings change: replacement %s (%s)\n", r.ID, r.Status)

		return
	}

	fmt.Fprintf(w, "A settings change is being rolled out: replacement %s (%s). The values above are the "+
		"current containers'.\n", r.ID, r.Status)
}

// fields prints one object as a two-column table, one row per field, with
// rounded borders and bold headers like every other listing in the CLI.
func fields(w io.Writer, rows [][2]string) {
	cell := tui.BaseTextStyle.Padding(0, 1)
	header := cell.Bold(true)

	t := table.New().Headers("FIELD", "VALUE").Border(lipgloss.RoundedBorder()).BorderStyle(tui.TableBorderStyle).
		StyleFunc(func(row, _ int) lipgloss.Style {
			if row == table.HeaderRow {
				return header
			}

			return cell
		})

	for _, r := range rows {
		t.Row(r[0], r[1])
	}

	fmt.Fprintln(w, t.String())
}

// valueCell spells one API value, with - for one the platform did not send.
func valueCell(v any) string {
	switch x := v.(type) {
	case *string:
		return cell(x, func(s string) string { return valueCell(s) })
	case *int64:
		return cell(x, func(n int64) string { return strconv.FormatInt(n, 10) })
	case *bool:
		return cell(x, strconv.FormatBool)
	case *time.Time:
		return cell(x, func(t time.Time) string { return t.UTC().Format(time.RFC3339) })
	case string:
		if strings.TrimSpace(x) == "" {
			return "-"
		}

		return x
	default:
		return fmt.Sprint(x)
	}
}

// cell spells a value the platform may leave out: - when it did.
func cell[T any](v *T, spell func(T) string) string {
	if v == nil {
		return "-"
	}

	return spell(*v)
}
