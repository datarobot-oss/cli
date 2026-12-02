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

package selffeatures

import (
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/table"
	"github.com/datarobot/cli/tui"
)

const (
	gateStatusCol = 3
	gateDocsCol   = 6
)

// render builds the text output: the active gates table, then the graduated
// gates table. Either section is replaced by a one-line note when empty.
func render(gates []GateOutput, graduated []GraduatedOutput) string {
	var b strings.Builder

	b.WriteString(tui.SubTitleStyle.Render("Feature gates"))
	b.WriteString("\n")

	if len(gates) == 0 {
		b.WriteString("No feature gates are registered in this version of dr.\n")
	} else {
		b.WriteString(gatesTable(gates).Render())
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(tui.SubTitleStyle.Render("Graduated (no longer needed)"))
	b.WriteString("\n")

	if len(graduated) == 0 {
		b.WriteString("No feature gates have graduated.\n")
	} else {
		b.WriteString(graduatedTable(graduated).Render())
		b.WriteString("\n")
	}

	return b.String()
}

func gatesTable(gates []GateOutput) *table.Table {
	nameStyle := tui.BaseTextStyle.
		Foreground(tui.GetAdaptiveColor(tui.DrPurple, tui.DrPurpleDark)).
		Padding(0, 1)
	cellStyle := tui.BaseTextStyle.Padding(0, 1)
	dimStyle := tui.DimStyle.Padding(0, 1)
	enabledStyle := tui.SuccessStyle.Padding(0, 1)

	// A docs column only earns its width once some gate has a docs page.
	withDocs := slices.ContainsFunc(gates, func(g GateOutput) bool { return g.DocsURL != "" })

	headers := []string{"NAME", "STAGE", "SINCE", "STATUS", "ENABLE WITH", "DESCRIPTION"}
	if withDocs {
		headers = append(headers, "DOCS")
	}

	t := table.New().
		Border(lipgloss.RoundedBorder()).
		BorderStyle(tui.TableBorderStyle).
		StyleFunc(func(row, col int) lipgloss.Style {
			switch {
			case row == table.HeaderRow:
				return cellStyle
			case col == 0:
				return nameStyle
			case col == gateStatusCol && gates[row].Enabled:
				return enabledStyle
			case col == gateDocsCol:
				return dimStyle
			default:
				return cellStyle
			}
		}).
		Headers(headers...)

	for _, g := range gates {
		t.Row(gateRow(g, withDocs)...)
	}

	return t
}

func gateRow(g GateOutput, withDocs bool) []string {
	status := statusDisabled
	if g.Enabled {
		status = statusEnabled
	}

	cells := []string{g.Name, g.Stage, g.Since, status, g.EnvVar + "=true", g.Description}
	if withDocs {
		cells = append(cells, g.DocsURL)
	}

	return cells
}

func graduatedTable(graduated []GraduatedOutput) *table.Table {
	nameStyle := tui.BaseTextStyle.
		Foreground(tui.GetAdaptiveColor(tui.DrPurple, tui.DrPurpleDark)).
		Padding(0, 1)
	cellStyle := tui.BaseTextStyle.Padding(0, 1)
	dimStyle := tui.DimStyle.Padding(0, 1)

	t := table.New().
		Border(lipgloss.RoundedBorder()).
		BorderStyle(tui.TableBorderStyle).
		StyleFunc(func(row, col int) lipgloss.Style {
			switch {
			case row == table.HeaderRow:
				return cellStyle
			case col == 0:
				return nameStyle
			case col == 2:
				return dimStyle
			default:
				return cellStyle
			}
		}).
		Headers("NAME", "GRADUATED IN", "NOTE")

	for _, g := range graduated {
		note := g.Note
		if note == "" {
			note = "-"
		}

		t.Row(g.Name, g.GraduatedIn, note)
	}

	return t
}
