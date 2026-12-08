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
	"os"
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

	// EnvsDirName holds one state directory per named environment, inside the
	// default state directory.
	EnvsDirName = "envs"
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

// Dir is the directory holding this project's machine-managed sync state:
// <projectDir>/.datarobot/workload, falling back to a legacy <projectDir>/.wapi
// that EnsureMigrated has not moved yet. The fallback is a stat rather than
// cached state, so a migration that cannot complete degrades to reading the
// old location instead of failing the command. It can go once the workload
// feature gate is removed.
func Dir(projectDir string) string {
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

// RollbackDir is the sync engine's backup tree for a single run. Callers go
// through this rather than joining the name themselves.
func RollbackDir(projectDir string) string {
	return RollbackDirEnv(projectDir, "")
}

// RollbackDirEnv is RollbackDir for one environment.
func RollbackDirEnv(projectDir, env string) string {
	return filepath.Join(EnvDir(projectDir, env), RollbackDirName)
}

// StaleRollbackDirs lists every place a rollback tree from a crashed sync
// could be sitting, current location first. Recovery looks wider than
// RollbackDir alone because a sync that crashed before the state directory
// moved leaves its backups under the legacy path, where nothing will relocate
// them if a current directory also exists. They are the only copy of the
// user's overwritten files.
func StaleRollbackDirs(projectDir string) []string {
	return StaleRollbackDirsEnv(projectDir, "")
}

// StaleRollbackDirsEnv is StaleRollbackDirs for one environment. A named
// environment has no legacy location, so it lists only its own tree.
func StaleRollbackDirsEnv(projectDir, env string) []string {
	if env != "" {
		return []string{filepath.Join(EnvDir(projectDir, env), RollbackDirName)}
	}

	current := filepath.Join(projectDir, RootDirName, StateDirName, RollbackDirName)
	legacy := filepath.Join(legacyDir(projectDir), RollbackDirName)

	return []string{current, legacy}
}

// ConfigPath is the project's config.json, exported so commands can name the
// real file when wrapping a read error rather than hard-coding a path.
func ConfigPath(projectDir string) string {
	return configPath(projectDir, "")
}

// ConfigPathEnv is ConfigPath for one environment.
func ConfigPathEnv(projectDir, env string) string {
	return configPath(projectDir, env)
}

// ManifestPath is the project's manifest.json, exported for the same reason
// as ConfigPath: diagnostics should name the real file, not re-derive it.
func ManifestPath(projectDir string) string {
	return manifestPath(projectDir, "")
}

// ManifestPathEnv is ManifestPath for one environment.
func ManifestPathEnv(projectDir, env string) string {
	return manifestPath(projectDir, env)
}

func configPath(projectDir, env string) string {
	return filepath.Join(EnvDir(projectDir, env), configFile)
}

func manifestPath(projectDir, env string) string {
	return filepath.Join(EnvDir(projectDir, env), manifestFile)
}

func historyPath(projectDir, env string) string {
	return filepath.Join(EnvDir(projectDir, env), HistoryFile)
}

func historyBackupPath(projectDir, env string) string {
	return filepath.Join(EnvDir(projectDir, env), historyBackupFile)
}

func gitignorePath(projectDir, env string) string {
	return filepath.Join(EnvDir(projectDir, env), gitignoreFile)
}

// The ignore file lives at the project root, not inside the state directory:
// it is authored and committed by the user, the same convention as .gitignore.
// The name comes from the package that reads it so the two cannot drift.
func ignorePath(projectDir string) string {
	return filepath.Join(projectDir, ignore.FileName)
}

// EnvDir is the state directory of one environment: Dir for the default
// environment ("") and <Dir>/envs/<env> otherwise. env must already have passed
// manifest.ValidateEnv, since it becomes a path segment.
func EnvDir(projectDir, env string) string {
	if env == "" {
		return Dir(projectDir)
	}

	return filepath.Join(projectDir, RootDirName, StateDirName, EnvsDirName, env)
}

// Exists reports whether the project's default environment is linked, at either
// the current or the legacy location. False if the path is a file rather than a
// directory, or if the directory exists only to hold environments: a named
// environment's state must not make the default look linked.
func Exists(projectDir string) bool {
	dir := Dir(projectDir)
	if !fsutil.DirExists(dir) {
		return false
	}

	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return true
	}

	for _, entry := range entries {
		if entry.Name() != EnvsDirName {
			return true
		}
	}

	return false
}

// ExistsEnv reports whether an environment is linked. The default environment
// ("") defers to Exists.
func ExistsEnv(projectDir, env string) bool {
	if env == "" {
		return Exists(projectDir)
	}

	return fsutil.DirExists(EnvDir(projectDir, env))
}

// StateDirs is every state directory the project has, current and legacy,
// for a caller removing the project's state rather than reading it: Dir
// prefers the current one, and a legacy tree left beside it would be found
// again once the current one is gone.
func StateDirs(projectDir string) []string {
	var dirs []string

	for _, dir := range []string{filepath.Join(projectDir, RootDirName, StateDirName), legacyDir(projectDir)} {
		if fsutil.DirExists(dir) {
			dirs = append(dirs, dir)
		}
	}

	return dirs
}

// StateDirsEnv is StateDirs for one environment: its own directory when it
// exists, nothing otherwise.
func StateDirsEnv(projectDir, env string) []string {
	if env == "" {
		return StateDirs(projectDir)
	}

	if dir := EnvDir(projectDir, env); fsutil.DirExists(dir) {
		return []string{dir}
	}

	return nil
}

// CheckoutsDir is the parent directory holding read-only version snapshots
// produced by `dr artifact code checkout`. Each snapshot is a sub-directory
// named after the full catalog version ID.
func CheckoutsDir(projectDir string) string {
	return CheckoutsDirEnv(projectDir, "")
}

// CheckoutsDirEnv is CheckoutsDir for one environment.
func CheckoutsDirEnv(projectDir, env string) string {
	return filepath.Join(EnvDir(projectDir, env), CheckoutsDirName)
}

// CheckoutDir is the snapshot directory for a single version, identified by
// its full catalog version ID.
func CheckoutDir(projectDir, versionID string) string {
	return CheckoutDirEnv(projectDir, "", versionID)
}

// CheckoutDirEnv is CheckoutDir for one environment.
func CheckoutDirEnv(projectDir, env, versionID string) string {
	return filepath.Join(CheckoutsDirEnv(projectDir, env), versionID)
}
