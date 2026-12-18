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

package wapi

import (
	"path/filepath"

	"github.com/datarobot/cli/internal/fsutil"
	"github.com/datarobot/cli/internal/workload/ignore"
)

// Exported names used by external callers (tests, sync commands).
const (
	// RootDirName is the single directory a project gives DataRobot. The CLI
	// already keeps its tool state under it, so sync state joins it rather
	// than claiming a second dot-entry at the project root.
	RootDirName = ".datarobot"

	// StateDirName is the sync state directory, nested inside RootDirName.
	// It is named after the product surface rather than the package, so the
	// path a user sees does not carry an internal codename.
	StateDirName = "workload"

	// LegacyDirName is where sync state lived before it moved under
	// RootDirName. EnsureMigrated relocates it.
	LegacyDirName = ".wapi"

	// RollbackDirName is the sync engine's per-run backup tree.
	RollbackDirName = ".rollback"

	HistoryFile      = "history.log"
	ManifestVersion  = 1
	CheckoutsDirName = ".checkouts"

	// EnvsDirName holds one state directory per named environment, beside the
	// default state directory rather than inside it: a named environment's
	// state must never make the default look linked, and the legacy .wapi
	// fallback must keep working after one is linked.
	EnvsDirName = "workload-envs"
)

// Internal layout constants. Stay private so consumers go through the
// helpers below rather than reconstructing paths by hand.
const (
	configFile        = "config.json"
	manifestFile      = "manifest.json"
	historyBackupFile = "history.log.1"
	gitignoreFile     = ".gitignore"

	gitignoreContents = "*\n"

	// Size threshold at which history.log rotates to history.log.1
	// (only one backup is retained).
	historyRotateBytes int64 = 1 << 20
)

// Target is one environment of one project: the pair every state path, state
// file and next-step hint depends on. Env is "" for the default environment,
// and otherwise must have passed manifest.ValidateEnv, since it becomes a path
// segment. Functions that need both take a Target instead of a directory and
// an environment string, so a caller cannot pass the directory and forget the
// environment.
type Target struct {
	Dir string
	Env string
}

// defaultDir is the directory holding the default environment's machine-managed
// sync state: <projectDir>/.datarobot/workload, falling back to a legacy
// <projectDir>/.wapi that EnsureMigrated has not moved yet. The fallback is a
// stat rather than cached state, so a migration that cannot complete degrades
// to reading the old location instead of failing the command. It can go once
// the workload feature gate is removed.
func defaultDir(projectDir string) string {
	current := filepath.Join(projectDir, RootDirName, StateDirName)
	if fsutil.DirExists(current) {
		return current
	}

	if legacy := legacyDir(projectDir); fsutil.DirExists(legacy) {
		return legacy
	}

	return current
}

func legacyDir(projectDir string) string {
	return filepath.Join(projectDir, LegacyDirName)
}

// StateDir is the directory holding the environment's sync state: the default
// state directory for the default environment and
// <Dir>/.datarobot/workload-envs/<Env> otherwise.
func (t Target) StateDir() string {
	if t.Env == "" {
		return defaultDir(t.Dir)
	}

	return filepath.Join(t.Dir, RootDirName, EnvsDirName, t.Env)
}

// RollbackDir is the sync engine's backup tree for a single run. Callers go
// through this rather than joining the name themselves.
func (t Target) RollbackDir() string {
	return filepath.Join(t.StateDir(), RollbackDirName)
}

// StaleRollbackDirs lists every place a rollback tree from a crashed sync
// could be sitting, current location first. Recovery looks wider than
// RollbackDir alone because a sync that crashed before the state directory
// moved leaves its backups under the legacy path, where nothing will relocate
// them if a current directory also exists. They are the only copy of the
// user's overwritten files. A named environment has no legacy location, so it
// lists only its own tree.
func (t Target) StaleRollbackDirs() []string {
	if t.Env != "" {
		return []string{t.RollbackDir()}
	}

	current := filepath.Join(t.Dir, RootDirName, StateDirName, RollbackDirName)
	legacy := filepath.Join(legacyDir(t.Dir), RollbackDirName)

	return []string{current, legacy}
}

// ConfigPath is the environment's config.json, exported so commands can name
// the real file when wrapping a read error rather than hard-coding a path.
func (t Target) ConfigPath() string {
	return filepath.Join(t.StateDir(), configFile)
}

// ManifestPath is the environment's manifest.json, exported for the same
// reason as ConfigPath: diagnostics should name the real file, not re-derive it.
func (t Target) ManifestPath() string {
	return filepath.Join(t.StateDir(), manifestFile)
}

func (t Target) historyPath() string {
	return filepath.Join(t.StateDir(), HistoryFile)
}

func (t Target) historyBackupPath() string {
	return filepath.Join(t.StateDir(), historyBackupFile)
}

func (t Target) gitignorePath() string {
	return filepath.Join(t.StateDir(), gitignoreFile)
}

// The ignore file lives at the project root, not inside the state directory:
// it is authored and committed by the user, the same convention as .gitignore.
// The name comes from the package that reads it so the two cannot drift.
func ignorePath(projectDir string) string {
	return filepath.Join(projectDir, ignore.FileName)
}

// Exists reports whether the environment is linked. The default environment
// is linked at either the current or the legacy location. False if the path is
// a file rather than a directory.
func (t Target) Exists() bool {
	return fsutil.DirExists(t.StateDir())
}

// StateDirs is every state directory the environment has, for a caller
// removing its state rather than reading it. The default environment has its
// current and its legacy directory: defaultDir prefers the current one, and a
// legacy tree left beside it would be found again once the current one is
// gone. A named environment has its own directory when it exists, nothing
// otherwise.
func (t Target) StateDirs() []string {
	if t.Env != "" {
		if dir := t.StateDir(); fsutil.DirExists(dir) {
			return []string{dir}
		}

		return nil
	}

	var dirs []string

	for _, dir := range []string{filepath.Join(t.Dir, RootDirName, StateDirName), legacyDir(t.Dir)} {
		if fsutil.DirExists(dir) {
			dirs = append(dirs, dir)
		}
	}

	return dirs
}

// CheckoutsDir is the parent directory holding read-only version snapshots
// produced by `dr artifact code checkout`. Each snapshot is a sub-directory
// named after the full catalog version ID.
func (t Target) CheckoutsDir() string {
	return filepath.Join(t.StateDir(), CheckoutsDirName)
}

// CheckoutDir is the snapshot directory for a single version, identified by
// its full catalog version ID.
func (t Target) CheckoutDir(versionID string) string {
	return filepath.Join(t.CheckoutsDir(), versionID)
}
