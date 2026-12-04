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
	gateStatusCol    = 3
	gateEnableCol    = 4
	gateDocsCol      = 6
	graduatedNoteCol = 2
	cellPadding      = 2
	descHeader       = "DESCRIPTION"

	// minDescWidth is the narrowest description column the table accepts
	// before falling back to the per-gate list.
	minDescWidth = 24

	listLabelWidth   = 15
	minListWrapWidth = 20
)

// render builds the text output: the active gates, then the graduated gates.
// Either section is replaced by a one-line note when empty. A positive width
// (the terminal's) bounds the output; zero leaves it at natural width.
func render(gates []GateOutput, graduated []GraduatedOutput, width int) string {
	var b strings.Builder

	b.WriteString(tui.SubTitleStyle.Render("Feature gates"))
	b.WriteString("\n")

	if len(gates) == 0 {
		b.WriteString("No feature gates are registered in this version of dr.\n")
	} else {
		b.WriteString(renderGates(gates, width))
		b.WriteString("\n")
	}

	b.WriteString("\n")
	b.WriteString(tui.SubTitleStyle.Render("Graduated (no longer needed)"))
	b.WriteString("\n")

	if len(graduated) == 0 {
		b.WriteString("No feature gates have graduated.\n")
	} else {
		b.WriteString(tui.RenderTableWithin(graduatedTable(graduated), width))
		b.WriteString("\n")
	}

	return b.String()
}

// renderGates fits the gates to width. The table narrows by wrapping the
// description; when that would leave the description too cramped, it falls
// back to one block per gate. The enable-with value never wraps, because a
// broken env var name can't be read or pasted.
func renderGates(gates []GateOutput, width int) string {
	t := gatesTable(gates)
	natural := t.Render()
	naturalWidth := lipgloss.Width(natural)

	if width <= 0 || naturalWidth <= width {
		return natural
	}

	descCol := lipgloss.Width(descHeader)

	for _, g := range gates {
		descCol = max(descCol, lipgloss.Width(g.Description))
	}

	if width-(naturalWidth-descCol-cellPadding) >= minDescWidth {
		return t.Width(width).Render()
	}

	return strings.TrimSuffix(gatesList(gates, width), "\n")
}

var (
	nameCellStyle = tui.BaseTextStyle.
			Foreground(tui.GetAdaptiveColor(tui.DrPurple, tui.DrPurpleDark)).
			Padding(0, 1)
	plainCellStyle = tui.BaseTextStyle.Padding(0, 1)
	dimCellStyle   = tui.DimStyle.Padding(0, 1)
)

// newTable builds a bordered table with plain headers and a highlighted
// first column; cell styles every other data cell.
func newTable(cell func(row, col int) lipgloss.Style, headers ...string) *table.Table {
	return table.New().
		Border(lipgloss.RoundedBorder()).
		BorderStyle(tui.TableBorderStyle).
		StyleFunc(func(row, col int) lipgloss.Style {
			switch {
			case row == table.HeaderRow:
				return plainCellStyle
			case col == 0:
				return nameCellStyle
			default:
				return cell(row, col)
			}
		}).
		Headers(headers...)
}

func gatesTable(gates []GateOutput) *table.Table {
	enabledStyle := tui.SuccessStyle.Padding(0, 1)

	// A fixed width keeps the table resizer from breaking an env var name.
	enableStyle := plainCellStyle.Width(maxEnableWidth(gates) + cellPadding)

	// A docs column only earns its width once some gate has a docs page.
	withDocs := slices.ContainsFunc(gates, func(g GateOutput) bool { return g.DocsURL != "" })

	headers := []string{"NAME", "STAGE", "SINCE", "STATUS", "ENABLE WITH", descHeader}
	if withDocs {
		headers = append(headers, "DOCS")
	}

	t := newTable(func(row, col int) lipgloss.Style {
		switch {
		case col == gateStatusCol && gates[row].Enabled:
			return enabledStyle
		case col == gateEnableCol:
			return enableStyle
		case col == gateDocsCol:
			return dimCellStyle
		default:
			return plainCellStyle
		}
	}, headers...)

	for _, g := range gates {
		t.Row(gateRow(g, withDocs)...)
	}

	return t
}

func gateRow(g GateOutput, withDocs bool) []string {
	cells := []string{g.Name, g.Stage, g.Since, statusText(g), enableWith(g), g.Description}
	if withDocs {
		cells = append(cells, g.DocsURL)
	}

	return cells
}

func statusText(g GateOutput) string {
	if g.Enabled {
		return statusEnabled
	}

	return statusDisabled
}

func enableWith(g GateOutput) string {
	return g.EnvVar + "=true"
}

func maxEnableWidth(gates []GateOutput) int {
	width := 0

	for _, g := range gates {
		width = max(width, lipgloss.Width(enableWith(g)))
	}

	return width
}

// gatesList renders one block per gate, for terminals too narrow for the
// table. Only the description wraps.
func gatesList(gates []GateOutput, width int) string {
	nameStyle := tui.BaseTextStyle.
		Foreground(tui.GetAdaptiveColor(tui.DrPurple, tui.DrPurpleDark)).
		Bold(true)

	var b strings.Builder

	for i, g := range gates {
		if i > 0 {
			b.WriteString("\n")
		}

		status := statusText(g)
		if g.Enabled {
			status = tui.SuccessStyle.Render(status)
		}

		b.WriteString(nameStyle.Render(g.Name) + "  " + status + "\n")
		writeListField(&b, "Stage", g.Stage+", since "+g.Since, 0)
		writeListField(&b, "Enable with", enableWith(g), 0)
		writeListField(&b, "Description", g.Description, width)

		if g.DocsURL != "" {
			writeListField(&b, "Docs", g.DocsURL, 0)
		}
	}

	return b.String()
}

// writeListField writes "  Label:  value", wrapping value under itself when
// a positive width leaves enough room to wrap into.
func writeListField(b *strings.Builder, label, value string, width int) {
	prefix := "  " + label + ":"
	prefix += strings.Repeat(" ", max(1, listLabelWidth-len(prefix)))

	if valueWidth := width - len(prefix); width > 0 && valueWidth >= minListWrapWidth {
		value = lipgloss.NewStyle().Width(valueWidth).Render(value)
	}

	indent := strings.Repeat(" ", len(prefix))

	for i, line := range strings.Split(value, "\n") {
		if i == 0 {
			b.WriteString(prefix)
		} else {
			b.WriteString(indent)
		}

		b.WriteString(strings.TrimRight(line, " ") + "\n")
	}
}

func graduatedTable(graduated []GraduatedOutput) *table.Table {
	t := newTable(func(_, col int) lipgloss.Style {
		if col == graduatedNoteCol {
			return dimCellStyle
		}

		return plainCellStyle
	}, "NAME", "GRADUATED IN", "NOTE")

	for _, g := range graduated {
		note := g.Note
		if note == "" {
			note = "-"
		}

		t.Row(g.Name, g.GraduatedIn, note)
	}

	return t
}
