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

package doctor

import (
	"context"
	"errors"
	"fmt"
	"runtime"

	core "github.com/datarobot/cli/internal/doctor"
	"github.com/datarobot/cli/internal/fsutil"
	"github.com/datarobot/cli/internal/workload/sync"
	"github.com/datarobot/cli/internal/workload/wapi"
)

// Skip reasons shared by the repair operations. The sync-in-progress reason
// is part of the --fix output contract (every gated repair carries it), so
// it must not be reworded.
const (
	// ReasonSyncInProgress is the skip reason every repair reports when the
	// global safety gate finds a live process holding the sync lock. A sync
	// writes manifest.json in its final phase, so no repair is safe under it.
	ReasonSyncInProgress = "sync in progress: another process holds the sync lock"

	// ReasonLockUninspectable is the skip reason every repair reports when
	// the lock cannot be inspected: a hidden live sync cannot be ruled out.
	ReasonLockUninspectable = "cannot inspect the sync lock; a sync may be in progress, so no repair is safe"

	// ReasonNoLinkedState is the skip reason for repairs that need linked
	// state (a readable config) when the project has none.
	ReasonNoLinkedState = "no linked state; run 'dr artifact code init <artifact-id>' first"
)

// RunFix executes the `doctor --fix` repair suite for projectDir and returns
// one action per repair in the pinned order: manifest rebuild, rollback
// clear.
//
// Global safety gate: the sync lock is probed first (non-creating probe,
// same logic as the local.lock check). When a live process holds the lock —
// or it cannot be inspected — ALL repairs are skipped with a reason, because
// a sync writes manifest.json in its final phase and must never be repaired
// underneath. The lock is then held for the repairs themselves, so a sync
// cannot start under them. --fix never touches the server; every write here
// is local.
func RunFix(ctx context.Context, projectDir string) []core.Action {
	return RunFixEnv(ctx, projectDir, "")
}

// RunFixEnv is RunFix for one environment's state.
func RunFixEnv(ctx context.Context, projectDir, env string) []core.Action {
	return runFixEnvWithGoos(ctx, projectDir, env, runtime.GOOS)
}

// runFixWithGoos is RunFix with the platform seam injected, so the windows
// gate path (flock not enforced) stays unit-testable on any host.
func runFixWithGoos(ctx context.Context, projectDir, goos string) []core.Action {
	return runFixEnvWithGoos(ctx, projectDir, "", goos)
}

func runFixEnvWithGoos(ctx context.Context, projectDir, env, goos string) []core.Action {
	gateCheck := newLockCheckWithGoos(projectDir, goos)
	gateCheck.env = env

	switch gate := gateCheck.Run(ctx); gate.Status {
	case core.StatusFAIL:
		return skipAllRepairs(ReasonSyncInProgress)
	case core.StatusWARN:
		return skipAllRepairs(ReasonLockUninspectable)
	case core.StatusSKIP:
		// Windows (flock is not enforced there, per RAPTOR-16928) or a
		// project with no linked state: no live holder can exist or be
		// detected, so the gate lets the repairs through.
	case core.StatusOK:
		// Nothing held (or no lock file at all): the gate is open.
	}

	// No state directory means nothing to lock and nothing to repair; the
	// repairs report that themselves.
	if !wapi.ExistsEnv(projectDir, env) {
		return []core.Action{fixManifest(projectDir, env), fixRollback(projectDir, env)}
	}

	lock, err := acquireRepairLock(projectDir, env, goos)
	if err != nil {
		return skipAllRepairs(ReasonSyncInProgress)
	}

	defer func() { _ = lock.Release() }()

	return []core.Action{
		fixManifest(projectDir, env),
		fixRollback(projectDir, env),
	}
}

// skipAllRepairs reports every repair as skipped with the given reason while
// the global safety gate blocks the run.
func skipAllRepairs(reason string) []core.Action {
	ids := []string{CheckIDManifest, CheckIDRollback}

	actions := make([]core.Action, 0, len(ids))

	for _, id := range ids {
		actions = append(actions, core.Action{ID: id, Status: core.ActionSkipped, Reason: reason})
	}

	return actions
}

// Seams for the two writes the manifest repair makes, so a test can fail one.
var (
	saveConfigFn   = wapi.SaveConfigEnv
	saveManifestFn = wapi.SaveManifestEnv
)

// fixManifest rebuilds manifest.json as an empty BASE and clears the config's
// last-synced version with it: an empty BASE that still claims a synced
// version makes the next sync skip the remote and upload every local file as
// new. With both cleared the next sync lists the remote and reconciles. The
// working tree is never touched. It requires a valid config: a corrupt
// config cannot name what the manifest should say, so the repair is skipped
// with a relink remedy.
func fixManifest(projectDir, env string) core.Action {
	cfg, err := wapi.LoadConfigEnv(projectDir, env)
	if err != nil {
		if errors.Is(err, wapi.ErrNotInitialized) {
			return core.Action{ID: CheckIDManifest, Status: core.ActionSkipped, Reason: ReasonNoLinkedState}
		}

		return core.Action{
			ID:     CheckIDManifest,
			Status: core.ActionSkipped,
			Reason: fmt.Sprintf(
				"config.json is corrupt or invalid (%s); the manifest cannot be rebuilt — run 'dr artifact code doctor --relink <artifact-id>'",
				corruptReason(err),
			),
		}
	}

	manifest, err := wapi.LoadManifestEnv(projectDir, env)

	needsRebuild := err != nil || manifestDivergesFromConfig(cfg, manifest)

	if !needsRebuild {
		return core.Action{ID: CheckIDManifest, Status: core.ActionNotNeeded}
	}

	// The config is cleared first, because that order fails safe: a config
	// with no synced version makes the next sync list the remote whatever the
	// manifest says, while an emptied manifest under a config that still
	// claims a version is the state this repair exists to undo.
	cleared := normalizeStringPtr(cfg.LastSyncedVersionID) != nil

	if cleared {
		cfg.LastSyncedVersionID = nil

		if err := saveConfigFn(projectDir, env, cfg); err != nil {
			return core.Action{
				ID:     CheckIDManifest,
				Status: core.ActionSkipped,
				Reason: fmt.Sprintf("clear lastSyncedVersionId in config.json: %v; nothing was changed", err),
			}
		}
	}

	rebuilt := wapi.Manifest{
		Version: wapi.ManifestVersion,
		Files:   map[string]wapi.FileMeta{},
	}

	if err := saveManifestFn(projectDir, env, rebuilt); err != nil {
		if !cleared {
			return core.Action{
				ID:     CheckIDManifest,
				Status: core.ActionSkipped,
				Reason: fmt.Sprintf("rebuild manifest.json: %v; nothing was changed", err),
			}
		}

		return core.Action{
			ID:     CheckIDManifest,
			Status: core.ActionPerformed,
			Reason: fmt.Sprintf("cleared lastSyncedVersionId, so the next sync lists the remote, but could not rebuild manifest.json: %v", err),
		}
	}

	return core.Action{
		ID:     CheckIDManifest,
		Status: core.ActionPerformed,
		Reason: "rebuilt manifest.json as an empty BASE and cleared lastSyncedVersionId; the next sync lists the remote and re-establishes the baseline",
	}
}

// manifestDivergesFromConfig reports whether the loaded manifest disagrees
// with the config's last-synced pointer (empty ≈ nil normalized). A missing
// or corrupt manifest is handled by the caller before this is consulted.
func manifestDivergesFromConfig(cfg wapi.Config, manifest wapi.Manifest) bool {
	return !pointersAgree(
		normalizeStringPtr(cfg.LastSyncedVersionID),
		normalizeStringPtr(manifest.SyncedVersionID),
	)
}

// fixRollback clears an interrupted rollback by restoring the backed-up
// files to the working tree and removing the .rollback/ tree(s). With no
// rollback tree present it reports not-needed.
func fixRollback(projectDir, env string) core.Action {
	present := false

	for _, dir := range wapi.StaleRollbackDirsEnv(projectDir, env) {
		if fsutil.DirExists(dir) {
			present = true

			break
		}
	}

	if !present {
		return core.Action{ID: CheckIDRollback, Status: core.ActionNotNeeded}
	}

	restored, err := sync.RestoreStaleIfPresentEnv(projectDir, env)
	if err != nil {
		return core.Action{
			ID:     CheckIDRollback,
			Status: core.ActionSkipped,
			Reason: fmt.Sprintf("restore interrupted rollback: %v", err),
		}
	}

	if !restored {
		// The tree vanished between the existence probe and the restore
		// (e.g. a racing cleanup). Nothing was restored, so nothing was done.
		return core.Action{ID: CheckIDRollback, Status: core.ActionNotNeeded}
	}

	return core.Action{
		ID:     CheckIDRollback,
		Status: core.ActionPerformed,
		Reason: "restored backed-up files to the working tree and removed .rollback/",
	}
}
