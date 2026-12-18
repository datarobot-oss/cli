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

package sync

import (
	"errors"
	"fmt"

	"github.com/datarobot/cli/internal/workload"
	drmanifest "github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/wapi"
)

// phase1Gather loads on-disk state, fetches the artifact, and computes
// the drift flag that decides whether Phase 2 calls allFiles or fast-paths.
func phase1Gather(e *Engine) error {
	cfg, err := wapi.LoadConfigEnv(e.projectDir, e.env())
	if err != nil {
		return fmt.Errorf("read %s: %w", wapi.ConfigPathEnv(e.projectDir, e.env()), err)
	}

	e.config = cfg

	manifest, err := wapi.LoadManifestEnv(e.projectDir, e.env())
	if err != nil {
		if errors.Is(err, wapi.ErrNotInitialized) {
			return fmt.Errorf("manifest missing: %w", err)
		}

		return fmt.Errorf("read manifest.json in %s: %w", wapi.EnvDir(e.projectDir, e.env()), err)
	}

	e.base = baseFromManifest(manifest)

	art, err := e.artifacts.Get(cfg.ArtifactID)
	if err != nil {
		return fmt.Errorf("fetch artifact %s: %w", cfg.ArtifactID, err)
	}

	// A locked artifact is immutable, so nothing can be pushed into it. That
	// refuses a sync, but it must not refuse a plan: `dr workload up` asks for
	// this diff before it decides what to do with the code, and on a locked
	// version what it decides is to mint a new one and roll onto it. Refusing
	// to count the files refuses the very deploy that gets past the lock, which
	// is how a locked artifact became a one-way door. Phase 5 checks again, so
	// the exemption cannot let a write through.
	if art.IsLocked() {
		if !e.previewOnly() {
			// The remedy names only commands the reader can run. A deploy
			// gets past a lock by minting a new version, but the command
			// that does it is not generally available, and a project
			// holding a committed manifest is no evidence that this user
			// has it.
			return fmt.Errorf(
				"artifact %s is locked (immutable); cannot sync.\n"+
					"  Syncing needs an unlocked artifact: make one with 'dr artifact create' (or in the "+
					"DataRobot UI), then delete %s and re-link with 'dr artifact code init <new-id>"+drmanifest.EnvFlag(e.env())+"'",
				art.ID, wapi.EnvDir(e.projectDir, e.env()))
		}

		e.lockedNote = fmt.Sprintf(
			"Artifact %s is locked, so this is a preview only: syncing into it needs a new version.", art.ID)
	}

	e.artifact = art

	if codeRef := workload.ExtractCodeRef(*art); codeRef != nil {
		e.remoteVer = codeRef.CatalogVersionID
	}

	e.drifted = drifted(e.remoteVer, cfg)

	return nil
}

// drifted reports whether the remote has to be listed rather than copied from
// the base: the artifact moved past the last synced version, or the last
// sync was push-only and left remote changes the base does not reflect.
func drifted(remoteVer string, cfg wapi.Config) bool {
	if remoteVer == "" {
		return false
	}

	return remoteVer != ptrOrEmpty(cfg.LastSyncedVersionID) || cfg.RemoteChangesSkipped
}

func baseFromManifest(m wapi.Manifest) BaseManifest {
	out := make(BaseManifest, len(m.Files))
	for k, v := range m.Files {
		out[k] = FileEntry{Hash: v.Hash, Size: v.Size, Executable: v.Executable}
	}

	return out
}
