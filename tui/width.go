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

package tui

import (
	"io"
	"os"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/table"
	"golang.org/x/term"
)

// TerminalWidth is the width of the terminal behind w, or 0 when w is not a
// terminal (a pipe, a file, a test buffer).
func TerminalWidth(w io.Writer) int {
	f, ok := w.(*os.File)
	if !ok {
		return 0
	}

	width, _, err := term.GetSize(int(f.Fd()))
	if err != nil || width <= 0 {
		return 0
	}

	return width
}

// RenderTableWithin renders t, narrowing it to maxWidth when it would be
// wider, so cells wrap instead of the terminal wrapping whole rows. A
// non-positive maxWidth leaves the table at its natural width.
func RenderTableWithin(t *table.Table, maxWidth int) string {
	rendered := t.Render()
	if maxWidth <= 0 || lipgloss.Width(rendered) <= maxWidth {
		return rendered
	}

	return t.Width(maxWidth).Render()
}
