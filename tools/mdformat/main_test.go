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
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, path string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte("# hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()

	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("git unavailable or failed (%v): %s", err, out)
	}
}

func relNames(t *testing.T, root string, files []string) map[string]bool {
	t.Helper()

	got := map[string]bool{}

	for _, f := range files {
		rel, err := filepath.Rel(root, f)
		if err != nil {
			t.Fatal(err)
		}

		got[filepath.ToSlash(rel)] = true
	}

	return got
}

func TestListMarkdownFilesSkipsIgnoredAndNestedRepos(t *testing.T) {
	root := t.TempDir()
	git(t, root, "init", "-q")

	writeFile(t, filepath.Join(root, ".gitignore"))
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("ignored/\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	writeFile(t, filepath.Join(root, "tracked.md"))
	writeFile(t, filepath.Join(root, "new.md"))
	writeFile(t, filepath.Join(root, "ignored", "x.md"))
	writeFile(t, filepath.Join(root, ".factory", "skill.md"))
	writeFile(t, filepath.Join(root, "worktree", "y.md"))
	git(t, root, "add", "tracked.md")

	// A nested repo stands in for a git worktree left under .aj/workspaces.
	git(t, filepath.Join(root, "worktree"), "init", "-q")

	files, err := listMarkdownFiles(root)
	if err != nil {
		t.Fatal(err)
	}

	got := relNames(t, root, files)

	for _, want := range []string{"tracked.md", "new.md"} {
		if !got[want] {
			t.Errorf("missing %s in %v", want, got)
		}
	}

	for _, bad := range []string{"ignored/x.md", ".factory/skill.md", "worktree/y.md"} {
		if got[bad] {
			t.Errorf("unexpected %s in %v", bad, got)
		}
	}
}

func TestListMarkdownFilesFallsBackToWalk(t *testing.T) {
	root := t.TempDir()

	writeFile(t, filepath.Join(root, "a.md"))
	writeFile(t, filepath.Join(root, "node_modules", "b.md"))

	files, err := listMarkdownFiles(root)
	if err != nil {
		t.Fatal(err)
	}

	got := relNames(t, root, files)
	if !got["a.md"] || got["node_modules/b.md"] {
		t.Errorf("unexpected files: %v", got)
	}
}
