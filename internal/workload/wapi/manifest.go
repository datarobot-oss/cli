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
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/datarobot/cli/internal/fsutil"
)

// FileMeta is the per-file entry in the BASE manifest. Hash is SHA-256 hex
// (64 chars) as produced by the sync engine. Executable is nil when the bit
// is unknown, as in a manifest written before it was tracked.
type FileMeta struct {
	Hash       string `json:"hash" validate:"required,dr_sha256hex"`
	Size       int64  `json:"size" validate:"gte=0"`
	Executable *bool  `json:"executable,omitempty"`
}

// Manifest is the parsed representation of the project's manifest.json — the BASE
// snapshot of "what both sides looked like the last time we successfully
// synced." Written by Initialize (empty) and by the sync engine.
//
// SyncedAt and SyncedVersionID use pointer semantics so that a freshly-init'd
// empty manifest round-trips with explicit JSON null values; the manifest is
// redundant with config.json so corruption of one is recoverable from the
// other.
type Manifest struct {
	Version         int                 `json:"version" validate:"eq=1"`
	SyncedAt        *time.Time          `json:"syncedAt"`
	SyncedVersionID *string             `json:"syncedVersionId" validate:"omitempty,dr_nonempty_ptr,dr_id"`
	Files           map[string]FileMeta `json:"files" validate:"dive"`
}

// LoadManifest reads and parses the project's manifest.json. Returns
// ErrNotInitialized if the state directory (or manifest.json inside it) is missing, and
// a *CorruptedError wrapping parse or semantic validation failures if the
// file is unreadable, malformed, or invalid.
func LoadManifest(projectDir string) (Manifest, error) {
	return LoadManifestEnv(projectDir, "")
}

// LoadManifestEnv is LoadManifest for one environment.
func LoadManifestEnv(projectDir, env string) (Manifest, error) {
	path := manifestPath(projectDir, env)

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Manifest{}, ErrNotInitialized
		}

		return Manifest{}, &CorruptedError{Path: path, Err: err}
	}

	var m Manifest

	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, &CorruptedError{Path: path, Err: err}
	}

	if m.Files == nil {
		m.Files = map[string]FileMeta{}
	}

	if err := validateManifest(m); err != nil {
		return Manifest{}, &CorruptedError{Path: path, Err: err}
	}

	return m, nil
}

// SaveManifest atomically writes the manifest to manifest.json. Returns
// ErrNotInitialized if the state directory does not exist.
func SaveManifest(projectDir string, m Manifest) error {
	return SaveManifestEnv(projectDir, "", m)
}

// SaveManifestEnv is SaveManifest for one environment.
func SaveManifestEnv(projectDir, env string, m Manifest) error {
	if err := writeManifest(projectDir, env, m); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotInitialized
		}

		return err
	}

	return nil
}

// writeManifest writes the manifest to manifest.json. Shared by SaveManifest
// (which maps os.ErrNotExist → ErrNotInitialized) and by Initialize.
func writeManifest(projectDir, env string, m Manifest) error {
	// Ensure JSON emits "files": {} rather than "files": null.
	if m.Files == nil {
		m.Files = map[string]FileMeta{}
	}

	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}

	return fsutil.AtomicWriteFile(manifestPath(projectDir, env), data)
}
