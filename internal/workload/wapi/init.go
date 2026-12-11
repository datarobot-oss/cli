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
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/datarobot/cli/internal/fsutil"
	"github.com/datarobot/cli/internal/version"
	"github.com/datarobot/cli/internal/workload/ignore"
)

// InitOptions carries the caller-supplied values that Initialize persists
// to config.json and the "init" history entry. CatalogID and
// LastSyncedVersionID are empty when the artifact has no committed code yet;
// empty strings serialize as JSON null.
type InitOptions struct {
	ArtifactID          string `validate:"required,dr_id"`
	CatalogID           string `validate:"omitempty,dr_id"`
	LastSyncedVersionID string `validate:"omitempty,dr_id"`

	// RolloutPending marks ArtifactID as a version a deploy is about to roll
	// onto, which Config.PendingRolloutArtifactID records.
	RolloutPending bool

	// Env is the environment being linked, "" for the default. It must have
	// passed manifest.ValidateEnv: it becomes a path segment.
	Env string
}

// Initialize creates the state directory at projectDir and writes all the
// bootstrap files: config.json, manifest.json (empty BASE), .gitignore ("*"),
// and an "init" entry in history.log. It also drops the starter ignore-file
// template at projectDir if the user has no ignore file yet, under either the
// current or the legacy name.
//
// Basic input validation happens before any filesystem changes (including
// creating projectDir or running mkdir for the state directory).
//
// projectDir is created (with any missing parents) if it does not already
// exist, matching the convenience of `git init <newdir>`.
//
// Returns ErrAlreadyLinked if the project is already linked, at either the
// current or the legacy location. On partial failure after mkdir, the
// incomplete tree is left in place for the user to inspect or remove manually
// rather than attempting rollback.
func Initialize(projectDir string, opts InitOptions) error {
	if err := validateInitOptions(opts); err != nil {
		return err
	}

	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		return fmt.Errorf("create project directory %s: %w", projectDir, err)
	}

	if err := createStateDir(projectDir, opts.Env); err != nil {
		return err
	}

	now := time.Now().UTC()

	cfg := Config{
		ArtifactID:          opts.ArtifactID,
		CatalogID:           stringPtr(opts.CatalogID),
		LastSyncedVersionID: stringPtr(opts.LastSyncedVersionID),
		CreatedAt:           now,
		CLIVersion:          version.Version,
	}

	if opts.RolloutPending {
		cfg.PendingRolloutArtifactID = stringPtr(opts.ArtifactID)
	}

	if err := writeConfig(projectDir, opts.Env, cfg); err != nil {
		return err
	}

	if err := writeManifest(projectDir, opts.Env, Manifest{Version: ManifestVersion}); err != nil {
		return err
	}

	if err := fsutil.AtomicWriteFile(gitignorePath(projectDir, opts.Env), []byte(gitignoreContents)); err != nil {
		return err
	}

	// Any name counts as having one, which is why this asks the package that
	// reads them rather than testing for the current name. Writing the default
	// template beside a tuned legacy file would not overwrite anything, but the
	// new name takes precedence when both exist, so the user's own patterns
	// would stop applying without a single byte of theirs being touched.
	if ignore.Locate(projectDir) == "" {
		if err := fsutil.AtomicWriteFile(ignorePath(projectDir), ignoreTemplate); err != nil {
			return err
		}
	}

	return AppendHistoryEnv(projectDir, opts.Env, HistoryEntry{
		"ts":        now.Format(time.RFC3339),
		"op":        "init",
		"artifact":  opts.ArtifactID,
		"catalog":   stringPtr(opts.CatalogID),
		"baseFiles": 0,
		"duration":  "0.0s",
	})
}

// createStateDir makes the state directory for a fresh link. Dir resolves to
// the legacy location when one is present, so an un-migrated project reports
// ErrAlreadyLinked rather than acquiring a second state directory.
func createStateDir(projectDir, env string) error {
	stateDir := EnvDir(projectDir, env)

	if err := os.MkdirAll(filepath.Dir(stateDir), 0o755); err != nil {
		return fmt.Errorf("create %s directory: %w", RootDirName, err)
	}

	err := os.Mkdir(stateDir, 0o755)
	if err == nil {
		return nil
	}

	if !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("create %s directory: %w", stateDir, err)
	}

	// The default's directory also holds the named environments, so it can
	// exist before the default is linked. That is not a link: Exists says so.
	if ExistsEnv(projectDir, env) {
		return ErrAlreadyLinked
	}

	return nil
}
