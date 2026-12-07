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
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/table"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTerminalWidthIsZeroForNonTerminals(t *testing.T) {
	assert.Equal(t, 0, TerminalWidth(new(bytes.Buffer)))

	f, err := os.Create(filepath.Join(t.TempDir(), "out.txt"))
	require.NoError(t, err)

	t.Cleanup(func() { _ = f.Close() })

	assert.Equal(t, 0, TerminalWidth(f))
}

func wideTable() *table.Table {
	return table.New().
		Border(lipgloss.RoundedBorder()).
		Headers("NAME", "NOTE").
		Row("a", strings.Repeat("word ", 30))
}

func TestRenderTableWithinNarrowsWideTables(t *testing.T) {
	natural := lipgloss.Width(wideTable().Render())
	require.Greater(t, natural, 60)

	assert.Equal(t, 60, lipgloss.Width(RenderTableWithin(wideTable(), 60)))
}

func TestRenderTableWithinKeepsNaturalWidth(t *testing.T) {
	natural := wideTable().Render()

	assert.Equal(t, natural, RenderTableWithin(wideTable(), 0), "zero width means unbounded")
	assert.Equal(t, natural, RenderTableWithin(wideTable(), 1000), "a table that fits is not stretched")
}
