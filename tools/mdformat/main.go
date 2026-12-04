// Copyright 2026 DataRobot, Inc. and its affiliates.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/fbiville/markdown-table-formatter/pkg/markdown"
)

// mdformat is a simple CLI tool to format Markdown files, with a focus on aligning tables.
// It is inspired by Obsidian.
func main() {
	checkMode := flag.Bool("check", false, "check mode: exit with code 1 if files need formatting")
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		fmt.Fprintf(os.Stderr, "usage: mdformat [-check] <file_or_dir> ...\n")
		os.Exit(1)
	}

	var exitCode int
	for _, arg := range args {
		if err := processPath(arg, *checkMode); err != nil {
			fmt.Fprintf(os.Stderr, "error: %v\n", err)
			exitCode = 1
		}
	}

	os.Exit(exitCode)
}

func processPath(path string, checkMode bool) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("stat %s: %w", path, err)
	}

	if info.IsDir() {
		files, err := listMarkdownFiles(path)
		if err != nil {
			return err
		}

		// Collect every unformatted file rather than aborting at the first:
		// a check that reports one offender per run sends CI into a
		// fix-one-rerun loop.
		var unformatted []string

		for _, filePath := range files {
			if err := processFile(filePath, checkMode); err != nil {
				unformatted = append(unformatted, filePath)
			}
		}

		if len(unformatted) > 0 {
			return fmt.Errorf("%d file(s) need formatting", len(unformatted))
		}

		return nil
	}

	return processFile(path, checkMode)
}

// skippedDirs are never descended into: the first two are tool state, and tmp
// is the repo's gitignored scratch space, whose files are nobody's output.
var skippedDirs = map[string]bool{".factory": true, "node_modules": true, "tmp": true}

// listMarkdownFiles returns the markdown files under root that this tool owns.
// Inside a git checkout it asks git, so gitignored files and nested worktrees
// or repos (agent scratch such as .aj/workspaces/*) are never examined, while
// tracked files and new not-yet-added files still are. Outside git it falls
// back to a plain directory walk.
func listMarkdownFiles(root string) ([]string, error) {
	files, err := gitMarkdownFiles(root)
	if err != nil {
		files, err = walkMarkdownFiles(root)
		if err != nil {
			return nil, err
		}
	}

	kept := files[:0]

	for _, filePath := range files {
		if !inSkippedDir(root, filePath) {
			kept = append(kept, filePath)
		}
	}

	return kept, nil
}

// inSkippedDir reports whether filePath sits below a directory in skippedDirs.
func inSkippedDir(root, filePath string) bool {
	rel, err := filepath.Rel(root, filePath)
	if err != nil {
		return false
	}

	parts := strings.Split(filepath.ToSlash(rel), "/")

	// The last element is the file itself, not a directory.
	for _, part := range parts[:len(parts)-1] {
		if skippedDirs[part] {
			return true
		}
	}

	return false
}

// gitMarkdownFiles lists markdown files git considers part of the working tree:
// tracked plus untracked-but-not-ignored. Git collapses a nested repository or
// worktree into a single directory entry, so its contents are never listed.
func gitMarkdownFiles(root string) ([]string, error) {
	cmd := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard", "--", ".")

	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}

	var files []string

	for _, rel := range strings.Split(string(out), "\x00") {
		if !strings.HasSuffix(rel, ".md") {
			continue
		}

		filePath := filepath.Join(root, filepath.FromSlash(rel))

		// A tracked file deleted from the working tree is still in the index.
		if info, err := os.Stat(filePath); err != nil || info.IsDir() {
			continue
		}

		files = append(files, filePath)
	}

	return files, nil
}

// walkMarkdownFiles is the non-git fallback; it also prunes skippedDirs early.
func walkMarkdownFiles(root string) ([]string, error) {
	var files []string

	err := filepath.Walk(root, func(filePath string, fileInfo os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if fileInfo.IsDir() && skippedDirs[fileInfo.Name()] {
			return filepath.SkipDir
		}

		if !fileInfo.IsDir() && strings.HasSuffix(fileInfo.Name(), ".md") {
			files = append(files, filePath)
		}

		return nil
	})

	return files, err
}

func processFile(filePath string, checkMode bool) error {
	content, err := os.ReadFile(filePath)
	if err != nil {
		return fmt.Errorf("read %s: %w", filePath, err)
	}

	originalContent := string(content)
	formatted := formatMarkdown(originalContent)

	if checkMode {
		if originalContent != formatted {
			fmt.Printf("%s needs formatting\n", filePath)
			return fmt.Errorf("file needs formatting")
		}
		return nil
	}

	if originalContent != formatted {
		if err := os.WriteFile(filePath, []byte(formatted), 0o644); err != nil {
			return fmt.Errorf("write %s: %w", filePath, err)
		}
		fmt.Printf("%s formatted\n", filePath)
	}

	return nil
}

func formatMarkdown(content string) string {
	scanner := bufio.NewScanner(strings.NewReader(content))
	var result strings.Builder
	var tableLines []string
	inFence := false

	// flush writes out a pending line group: as a formatted table only when it
	// really is one (a separator row directly under the header), verbatim
	// otherwise, so prose that merely contains pipes is never rearranged.
	flush := func() {
		if len(tableLines) > 1 && isSeparatorRow(parseCells(tableLines[1])) {
			for _, fmtLine := range formatTable(tableLines) {
				result.WriteString(fmtLine)
				result.WriteString("\n")
			}
		} else {
			for _, line := range tableLines {
				result.WriteString(line)
				result.WriteString("\n")
			}
		}

		tableLines = nil
	}

	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)

		// Fenced code is opaque: pipes there are shell pipelines, literals,
		// or ASCII layouts, never table syntax this tool may rewrite.
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			flush()
			inFence = !inFence
			result.WriteString(line)
			result.WriteString("\n")

			continue
		}

		if !inFence && isTableLine(line) {
			tableLines = append(tableLines, line)

			continue
		}

		flush()
		result.WriteString(line)
		result.WriteString("\n")
	}

	flush()

	return result.String()
}

// isTableLine reports whether the line could belong to a table: GitHub table
// syntax starts the row with a pipe, and everything else with a pipe in it
// (prose, bullet text, inline command alternatives) is left alone.
func isTableLine(line string) bool {
	return strings.HasPrefix(strings.TrimSpace(line), "|")
}

func formatTable(lines []string) []string {
	if len(lines) < 2 {
		return lines
	}

	var headers []string
	var rows [][]string

	for i, line := range lines {
		cells := parseCells(line)

		// First row is headers
		if i == 0 {
			headers = cells
			continue
		}

		// Skip separator row
		if isSeparatorRow(cells) {
			continue
		}

		// Rest are data rows
		rows = append(rows, cells)
	}

	if len(headers) == 0 {
		return lines
	}

	// Use fbiville library to format with pretty printing
	table, err := markdown.NewTableFormatterBuilder().
		WithPrettyPrint().
		Build(headers...).
		Format(rows)
	if err != nil {
		// Fall back to original lines if formatting fails
		return lines
	}

	return strings.Split(strings.TrimSpace(table), "\n")
}

func parseCells(line string) []string {
	trimmed := strings.TrimSpace(line)
	trimmed = strings.TrimPrefix(trimmed, "|")
	trimmed = strings.TrimSuffix(trimmed, "|")

	parts := strings.Split(trimmed, "|")
	cells := make([]string, 0, len(parts))
	for _, part := range parts {
		cells = append(cells, strings.TrimSpace(part))
	}

	return cells
}

func isSeparatorRow(cells []string) bool {
	if len(cells) == 0 {
		return false
	}

	for _, cell := range cells {
		trimmed := strings.TrimSpace(cell)
		if !isSeparatorCell(trimmed) {
			return false
		}
	}

	return true
}

func isSeparatorCell(cell string) bool {
	if len(cell) == 0 {
		return false
	}

	for _, ch := range cell {
		if ch != ':' && ch != '-' {
			return false
		}
	}

	return true
}
