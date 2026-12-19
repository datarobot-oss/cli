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
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/datarobot/cli/internal/testutil"
	"github.com/datarobot/cli/internal/workload"
	"github.com/datarobot/cli/internal/workload/ignore"
	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests in this file pin the Phase 7 discard-first ordering: the rollback
// directory must be discarded at Phase 7 ENTRY, before any state write, not
// after the last one succeeds.
//
// The hazard this guards: e.rollback is assigned only after Phase 5 executed
// the whole plan successfully, but a Phase 7 failure (SaveManifest or
// SaveConfig) returns early. If the discard sits below the state writes, a
// write failure strands the rollback dir. The next run's Phase 0
// (RestoreStaleIfPresent) then blindly copies the pre-sync bytes back into
// the working tree, the advanced manifest makes the diff classify them as
// local edits, and the sync re-uploads the stale bytes over the remote —
// a self-perpetuating corruption chain with no prompt and no error.

// rollbackDiscardScenario builds a synced project whose next sync carries one
// upload (a.py, locally modified) and one download (b.py, remotely modified).
// The download is the point: downloads are backed up into the rollback tree,
// so the rollback covers b.py's pre-sync bytes and a stranded rollback dir
// has real bytes to resurrect. An uploads-only plan would strand an empty
// rollback dir and could not demonstrate the corruption.
//
// Server timeline: ver-synced (what the project was synced at) → ver-remote
// (b.py changed remotely, drift) → ver-new (created by this sync's apply,
// which uploads the local a.py on top of ver-remote).
type rollbackDiscardScenario struct {
	dir      string
	fake     *fakeFilesClient
	engine   *Engine
	plan     *SyncPlan
	origA    string // a.py content at sync time
	newA     string // a.py content after the local edit
	origB    string // b.py content at sync time
	remoteB  string // b.py content after the remote edit
	rollDir  string
	cfgBytes []byte // config.json bytes captured before the run
}

// setupRollbackDiscardScenario wires the scenario and returns it after Plan(),
// so the caller can inject a Phase 7 fault and then Execute.
func setupRollbackDiscardScenario(t *testing.T) *rollbackDiscardScenario {
	return setupRollbackDiscardScenarioWithPatchHook(t, nil)
}

// setupRollbackDiscardScenarioWithPatchHook is the hook-aware variant. The
// hook, when non-nil, replaces the no-op PatchCodeRef fake: it runs at the
// very end of Phase 5 — after every backup, download, delete, and upload,
// with the rollback dir already on disk but Phase 7 not yet entered — which
// is exactly the window a Phase 7-entry fault must land in.
func setupRollbackDiscardScenarioWithPatchHook(t *testing.T, patchHook func(artifactID, catalogID, catalogVersionID string) error) *rollbackDiscardScenario {
	t.Helper()

	const (
		catalogID  = "cid-synced"
		oldVersion = "ver-synced"
		remoteVer  = "ver-remote"
		newVersion = "ver-new"
	)

	s := &rollbackDiscardScenario{
		origA:   "aaa\n",
		newA:    "AAAA\n",
		origB:   "bbb\n",
		remoteB: "BBBB-remote\n",
	}

	s.dir = syncedProject(t, map[string]string{
		"a.py": s.origA,
		"b.py": s.origB,
	}, catalogID, oldVersion)

	// Pending local change: a.py becomes an upload.
	modifyFile(t, s.dir, "a.py", s.newA)

	// The remote moved ahead: ver-remote holds the edited b.py. ApplyStage
	// merges the staged a.py into this version, producing ver-new.
	// withVersionContent seeds both the metadata and the downloadable
	// bytes in one step, so the download of b.py serves the remote bytes.
	drignoreBytes, err := os.ReadFile(filepath.Join(s.dir, ignore.FileName))
	require.NoError(t, err)

	s.fake = (&fakeFilesClient{
		catalogID: catalogID,
		stageID:   "stage-1",
		versionID: newVersion,
	}).withVersionContent(catalogID, remoteVer, map[string][]byte{
		"a.py":          []byte(s.origA),
		"b.py":          []byte(s.remoteB),
		ignore.FileName: drignoreBytes,
	})

	// The artifact's codeRef still points at ver-remote, so Phase 1 detects
	// drift against the stale config and fetches real remote state.
	e, err := newWithDeps(wapi.Target{Dir: s.dir}, Options{Yes: true}, Deps{
		Files: s.fake,
		Artifacts: &fakeArtifactStore{
			GetFn: func(id string) (*workload.Artifact, error) {
				return draftArtifact(id, catalogID, remoteVer), nil
			},

			PatchFn: patchHook,
		},
		Now: time.Now,
	})
	require.NoError(t, err)

	t.Cleanup(func() { _ = e.Close() })

	s.engine = e
	s.rollDir = wapi.Target{Dir: s.dir}.RollbackDir()

	cfg, err := os.ReadFile(wapi.Target{Dir: s.dir}.ConfigPath())
	require.NoError(t, err)

	s.cfgBytes = cfg

	s.plan, err = e.Plan()
	require.NoError(t, err)

	require.Len(t, s.plan.Uploads, 1, "a.py must be the one upload")
	require.Equal(t, "a.py", s.plan.Uploads[0].Path)
	require.Len(t, s.plan.Downloads, 1, "b.py must be the one download")
	require.Equal(t, "b.py", s.plan.Downloads[0].Path)

	return s
}

// replaceFileWithDir removes a state file and recreates it as a directory, so
// AtomicWriteFile's rename fails when the engine next writes it. Phase 1 has
// already loaded the real file, so the fault hits only Phase 7.
func replaceFileWithDir(t *testing.T, path string) {
	t.Helper()

	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Mkdir(path, 0o755))

	t.Cleanup(func() { _ = os.RemoveAll(path) })
}

// assertNoRollbackDir asserts the rollback location is empty — the property
// a Phase 7 outcome must never violate. Non-fatal so a red run reports the
// full downstream corruption (stale restore, false uploads) alongside it.
func assertNoRollbackDir(t *testing.T, rollDir string) {
	t.Helper()

	_, err := os.Stat(rollDir)
	assert.True(t, os.IsNotExist(err),
		"rollback directory must not survive the Phase 7 outcome at %s", rollDir)
}

// TestPhase7SaveConfigFailure_DiscardsRollback_NextRunNoFalseUploads is the
// main regression: SaveConfig fails AFTER SaveManifest advanced the manifest.
// The rollback dir must already be gone (discarded at Phase 7 entry), and the
// next run must reconcile from the remote without resurrecting b.py's
// pre-sync bytes as a false LOCAL_MODIFIED upload. Every leg of the next-run
// half drives the production entry point Run(); config convergence — the
// self-healing of the manifest-ahead-of-config asymmetry — is asserted only
// through the sync after that, which has real work to do, because Run
// short-circuits empty plans before Execute and Phase 7 never runs on them.
//
// Fulfills VAL-ROLLBACK-001 (SaveConfig-failure leg) and VAL-ROLLBACK-002.
func TestPhase7SaveConfigFailure_DiscardsRollback_NextRunNoFalseUploads(t *testing.T) {
	const (
		catalogID  = "cid-synced"
		oldVersion = "ver-synced"
		newVersion = "ver-new"
	)

	s := setupRollbackDiscardScenario(t)

	// Fault: SaveConfig's atomic write fails (config.json is now a
	// directory). SaveManifest has already run by the time the write is
	// attempted, so the manifest advances while config stays stale.
	replaceFileWithDir(t, wapi.Target{Dir: s.dir}.ConfigPath())

	_, err := s.engine.Execute(s.plan)

	require.Error(t, err, "phase 7 must fail when SaveConfig fails")
	assert.Contains(t, err.Error(), "save config",
		"error must come from SaveConfig, not an earlier step")

	// The manifest DID advance (SaveManifest ran first): it records ver-new
	// with the streamed upload hash for a.py and the remote hash for b.py.
	manifest, err := wapi.Target{Dir: s.dir}.LoadManifest()
	require.NoError(t, err)

	require.NotNil(t, manifest.SyncedVersionID)
	assert.Equal(t, newVersion, *manifest.SyncedVersionID,
		"manifest must be advanced past the failed SaveConfig")
	assert.Equal(t, sha256Hex([]byte(s.newA)), manifest.Files["a.py"].Hash,
		"manifest must record the uploaded a.py hash")
	assert.Equal(t, sha256Hex([]byte(s.remoteB)), manifest.Files["b.py"].Hash,
		"manifest must record the downloaded b.py hash")

	// The rollback dir must be GONE. Discarding only after the state writes
	// strands it here, and the stranded dir is what resurrects stale bytes
	// on the next run.
	assertNoRollbackDir(t, s.rollDir)

	// The working tree keeps the synced bytes: a.py holds the local edit,
	// b.py holds the downloaded remote content. Nothing may restore over it.
	bOnDisk, err := os.ReadFile(filepath.Join(s.dir, "b.py"))
	require.NoError(t, err)

	assert.Equal(t, s.remoteB, string(bOnDisk),
		"b.py must keep the downloaded remote content — no pre-sync restore")

	// Restore config.json with its pre-sync bytes: in the real world the
	// atomic write never landed, so the file keeps its old content.
	cPath := wapi.Target{Dir: s.dir}.ConfigPath()

	require.NoError(t, os.RemoveAll(cPath))

	// gosec's taint analysis does not flag this write today, so no nolint
	// directive is needed here; if a future gosec flags it again, add one
	// back with the G703 rationale.
	require.NoError(t, os.WriteFile(cPath, s.cfgBytes, 0o644))

	staleCfg, err := wapi.Target{Dir: s.dir}.LoadConfig()
	require.NoError(t, err)

	require.NotNil(t, staleCfg.LastSyncedVersionID)
	assert.Equal(t, oldVersion, *staleCfg.LastSyncedVersionID,
		"config.json must still hold the pre-sync version — the drift the next run must detect")

	// --- Next run: must reconcile from the remote, not from stale bytes ---

	all, err := s.fake.AllFiles(catalogID, newVersion)
	require.NoError(t, err)

	fake2 := (&fakeFilesClient{
		catalogID: catalogID,
		stageID:   "stage-2",
		versionID: newVersion,
	}).withVersion(catalogID, newVersion, all)

	// The codeRef now points at ver-new: run 1's PatchCodeRef succeeded
	// before Phase 7 failed, so the artifact genuinely moved ahead.
	e2, err := newWithDeps(wapi.Target{Dir: s.dir}, Options{Yes: true}, Deps{
		Files: fake2,
		Artifacts: &fakeArtifactStore{
			GetFn: func(id string) (*workload.Artifact, error) {
				return draftArtifact(id, catalogID, newVersion), nil
			},
			PatchFn: func(_, _, _ string) error { return nil },
		},
		Now: time.Now,
	})
	require.NoError(t, err)

	t.Cleanup(func() { _ = e2.Close() })

	// The next sync goes through Run() — the production entry point, where
	// the plan and the execute decision both live. The fake's server state
	// is AllFiles on the version this sync's apply created, so BASE (the
	// advanced manifest) == REMOTE and the disk matches both: the honest
	// plan is empty. What must still happen is the round-trip — config
	// still names the old version, so drift was detected and the real
	// remote fetched, no silent fast path. What must NOT happen is a false
	// upload for the rollback-covered path, or Execute: Run short-circuits
	// empty plans before Execute, so Phase 7 never runs on this sync. No
	// production caller reaches Execute with an empty plan, so a test that
	// forced one there would assert a convergence path that cannot happen;
	// convergence is asserted below through the only production path that
	// reaches it — a subsequent sync with real work.
	result2, err := e2.Run()
	require.NoError(t, err)
	require.NotNil(t, result2)

	// No stale restore: with the rollback discarded at entry, Phase 0 has
	// nothing to resurrect. Pre-fix, this is true AND b.py has been rolled
	// back to its pre-sync bytes.
	assert.False(t, e2.StaleRollbackRestored(),
		"the next run must not restore a stale rollback — the rollback dir was discarded at Phase 7 entry")

	// Drift was detected (config names the old version, the artifact the
	// new one): AllFiles was fetched, not fast-pathed.
	assert.Equal(t, 1, fake2.AllFilesCalls(),
		"drift must trigger an AllFiles round-trip, not the fast path")

	// The plan Run computed must not contain false LOCAL_MODIFIED /
	// LOCAL_ADDED uploads for the rollback-covered paths. b.py is the
	// covered path here: its manifest entry (advanced) matches the remote,
	// so there is nothing to upload. Pre-fix, the resurrected pre-sync bytes
	// are classified as LOCAL_MODIFIED and silently re-uploaded over the
	// remote.
	assert.Empty(t, e2.plan.Uploads,
		"the next run must not upload anything for rollback-covered paths — got %v", e2.plan.Uploads)
	assert.True(t, e2.plan.IsEmpty(),
		"the next run's plan must reconcile from the remote and be empty")

	// Run returned WITHOUT executing. The empty-plan short-circuit fires
	// before Execute, so no upload-side call was issued at all.
	assert.Equal(t, 0, fake2.CreateStageCalls(),
		"the empty-plan sync must not stage anything — Run returns before Execute")
	assert.Equal(t, 0, fake2.UploadToStageCalls(),
		"the empty-plan sync must not upload anything — Run returns before Execute")
	assert.Equal(t, 0, fake2.ApplyStageCalls(),
		"the empty-plan sync must not apply anything — Run returns before Execute")

	assert.Empty(t, result2.NewVersion,
		"the empty-plan run creates no new version — Phase 7 never ran")

	// Phase 7 never ran, so config.json still holds the pre-sync version
	// while the manifest holds the advanced one. That asymmetry is the safe
	// one: the version mismatch makes every later sync detect drift and
	// fetch the real remote, so the window self-heals at the first sync
	// with actual work — which is what the leg below drives.
	stillStaleCfg, err := wapi.Target{Dir: s.dir}.LoadConfig()
	require.NoError(t, err)

	require.NotNil(t, stillStaleCfg.LastSyncedVersionID)
	assert.Equal(t, oldVersion, *stillStaleCfg.LastSyncedVersionID,
		"config must still hold the pre-sync version — Run short-circuits the empty plan, so Phase 7 never runs")

	// --- Convergence needs a sync with real work ---

	// Only a plan with actual work makes Run reach Execute, and only the
	// Phase 7 reached that way converges config. Modify a.py — NOT b.py:
	// b.py is the rollback-covered path whose absence from every upload plan
	// is this test's core claim, so the real-work leg must leave it
	// untouched and prove it is still not uploaded alongside genuine work.
	realWorkA := "AAAA-real-work\n"

	modifyFile(t, s.dir, "a.py", realWorkA)

	e3, err := newWithDeps(wapi.Target{Dir: s.dir}, Options{Yes: true}, Deps{
		Files: fake2,
		Artifacts: &fakeArtifactStore{
			GetFn: func(id string) (*workload.Artifact, error) {
				return draftArtifact(id, catalogID, newVersion), nil
			},
			PatchFn: func(_, _, _ string) error { return nil },
		},
		Now: time.Now,
	})
	require.NoError(t, err)

	t.Cleanup(func() { _ = e3.Close() })

	result3, err := e3.Run()
	require.NoError(t, err)
	require.NotNil(t, result3)

	// a.py is the one real upload; b.py must STILL be absent — the
	// rollback-covered path produces no false upload even in a sync that
	// genuinely has work to do.
	require.Len(t, e3.plan.Uploads, 1,
		"the modified a.py must be the one real upload — b.py must not appear")
	assert.Equal(t, "a.py", e3.plan.Uploads[0].Path)
	assert.Equal(t, 1, result3.UploadedCount,
		"the real-work sync must report the upload it performed")
	assert.Equal(t, 1, fake2.ApplyStageCalls(),
		"the real-work sync must execute its plan")

	// Config must now converge to the version the manifest already records —
	// the honest self-healing path: a sync with real work through Run(),
	// never a forced Execute on an empty plan.
	convergedCfg, err := wapi.Target{Dir: s.dir}.LoadConfig()
	require.NoError(t, err)

	require.NotNil(t, convergedCfg.LastSyncedVersionID)
	assert.Equal(t, newVersion, *convergedCfg.LastSyncedVersionID,
		"config must converge to the manifest's version once a sync has real work")

	// Three-way consistency after convergence: manifest hash == server
	// checksum for every file.
	convergedManifest, err := wapi.Target{Dir: s.dir}.LoadManifest()
	require.NoError(t, err)

	serverFiles, err := fake2.AllFiles(catalogID, newVersion)
	require.NoError(t, err)

	for path, fm := range convergedManifest.Files {
		serverFM, ok := serverFiles[path]
		require.True(t, ok, "server must hold %s after convergence", path)

		assert.Equal(t, serverFM.Hash, fm.Hash,
			"manifest hash for %s must match the server after convergence", path)
	}
}

// TestPhase7SaveManifestFailure_DiscardsRollback pins the other write-failure
// leg of VAL-ROLLBACK-001: SaveManifest itself fails. The discard-first
// ordering has already removed the rollback dir by then, so no Phase 7
// outcome — not even the earliest write failing — strands it.
func TestPhase7SaveManifestFailure_DiscardsRollback(t *testing.T) {
	s := setupRollbackDiscardScenario(t)

	// Fault: SaveManifest's atomic write fails (manifest.json is now a
	// directory). Neither state file advances past this point.
	replaceFileWithDir(t, filepath.Join(wapi.Target{Dir: s.dir}.StateDir(), "manifest.json"))

	_, err := s.engine.Execute(s.plan)

	require.Error(t, err, "phase 7 must fail when SaveManifest fails")
	assert.Contains(t, err.Error(), "save manifest",
		"error must come from SaveManifest, not an earlier step")

	// Discard-first means the rollback dir is already gone even though the
	// very first state write failed.
	assertNoRollbackDir(t, s.rollDir)

	// config.json must not have advanced — SaveConfig runs after the failed
	// SaveManifest.
	cfg, err := wapi.Target{Dir: s.dir}.LoadConfig()
	require.NoError(t, err)

	require.NotNil(t, cfg.LastSyncedVersionID)
	assert.Equal(t, "ver-synced", *cfg.LastSyncedVersionID,
		"config must not advance when SaveManifest fails")
}

// TestPhase7CleanSuccessDiscardsRollback pins the no-failure leg of
// VAL-ROLLBACK-001 for completeness: a fully successful Phase 7 also leaves
// no rollback dir behind. The interruption tests already assert this for an
// uploads-only plan; this variant covers a plan that also downloads.
func TestPhase7CleanSuccessDiscardsRollback(t *testing.T) {
	s := setupRollbackDiscardScenario(t)

	result, err := s.engine.Execute(s.plan)
	require.NoError(t, err)
	require.NotNil(t, result)

	assertNoRollbackDir(t, s.rollDir)

	// The synced state must reflect the applied plan.
	manifest, err := wapi.Target{Dir: s.dir}.LoadManifest()
	require.NoError(t, err)

	assert.Equal(t, sha256Hex([]byte(s.newA)), manifest.Files["a.py"].Hash)
	assert.Equal(t, sha256Hex([]byte(s.remoteB)), manifest.Files["b.py"].Hash)
}

// TestPhase7DiscardFailure_AbortsBeforeStateWrites covers the one Phase 7
// failure mode the write-failure tests above cannot reach: Discard itself
// failing. The fault rides Phase 5's final step (PatchCodeRef), which fires
// after the rollback dir exists but before Phase 7 runs, and strips write
// permission from the rollback dir so Discard's os.RemoveAll fails.
//
// Phase 7 must abort with a wrapped error BEFORE SaveManifest/SaveConfig.
// At entry nothing has been persisted, so un-advanced state plus the
// surviving rollback dir is exactly the recoverable mid-Phase-5 outcome:
// the next run's stale-rollback restore puts back pre-sync bytes that the
// un-advanced manifest still matches, and the next diff schedules downloads,
// not false uploads. Swallowing the error instead (the pre-fix behavior)
// strands the rollback dir next to ADVANCED state, and that same stale
// restore resurrects pre-sync bytes as phantom local edits which the next
// sync silently re-uploads over the remote.
func TestPhase7DiscardFailure_AbortsBeforeStateWrites(t *testing.T) {
	testutil.SkipIfWindows(t, "fault injection relies on POSIX directory permissions; windows ignores them")

	// The fault is a chmod, which root bypasses: without this guard the
	// Discard succeeds, no error is returned, and the test fails on its own
	// setup rather than on the ordering it pins.
	testutil.SkipIfRoot(t)

	// Declare first so the hook closure can read s.rollDir: the hook fires
	// during Execute, long after the assignment completes.
	var s *rollbackDiscardScenario

	s = setupRollbackDiscardScenarioWithPatchHook(t, func(_, _, _ string) error {
		// Phase 5's last step: make the rollback dir unremovable so the
		// Phase 7 entry Discard fails. The hook itself must succeed so
		// Phase 5 completes and Phase 7 is genuinely reached.
		if err := os.Chmod(s.rollDir, 0o555); err != nil {
			return fmt.Errorf("fault: chmod rollback dir: %w", err)
		}

		return nil
	})

	// Restore permissions before t.TempDir cleanup so the read-only dir can
	// be removed; cleanup runs LIFO, so this lands ahead of the TempDir one.
	// Nil-guarded: if scenario setup itself fails, s (or s.rollDir) may never
	// have been assigned and the cleanup must not dereference it.
	t.Cleanup(func() {
		if s == nil || s.rollDir == "" {
			return
		}

		_ = os.Chmod(s.rollDir, 0o755)
	})

	preManifest, err := os.ReadFile(filepath.Join(wapi.Target{Dir: s.dir}.StateDir(), "manifest.json"))
	require.NoError(t, err)

	_, err = s.engine.Execute(s.plan)

	require.Error(t, err, "Phase 7 must abort when the rollback dir cannot be discarded")
	assert.Contains(t, err.Error(), "discard rollback",
		"error must be the wrapped Discard failure, not a later write error")

	// No state write may have happened: the manifest stays byte-identical to
	// its pre-sync content, and config does not advance.
	postManifest, err := os.ReadFile(filepath.Join(wapi.Target{Dir: s.dir}.StateDir(), "manifest.json"))
	require.NoError(t, err)

	assert.Equal(t, preManifest, postManifest,
		"manifest.json must be untouched when Discard fails at Phase 7 entry")

	cfg, err := wapi.Target{Dir: s.dir}.LoadConfig()
	require.NoError(t, err)

	require.NotNil(t, cfg.LastSyncedVersionID)
	assert.Equal(t, "ver-synced", *cfg.LastSyncedVersionID,
		"config.json must not advance when Discard fails at Phase 7 entry")

	// The rollback dir survives the failed Discard — that is the fault. Its
	// presence is safe only because no state advanced (asserted above): the
	// next run's stale-rollback recovery restores it against un-advanced
	// state, which is the recoverable mid-Phase-5 outcome.
	_, statErr := os.Stat(s.rollDir)
	assert.NoError(t, statErr, "the unremovable rollback dir must still be present after the abort")
}
