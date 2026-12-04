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

package tokenpool

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/datarobot/cli/internal/features"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pool is a pool as the API answers it: sized by hand, with latency targets.
const pool = `{"name":"org-model","tokensPerMinute":100000,"requestsPerMinute":null,"objective":"latency",
  "latencyTargets":{"ttftMs":2000,"itlMs":30},"concurrencySlots":"auto",
  "sizing":{"source":"manual","calibrationId":null},
  "status":{"phase":"Active","currentCapacity":{"tokensPerSecond":1667,"concurrencySlots":64},"reservedTokensPerMinute":30000}}`

func TestCmd_IsGatedAndAliased(t *testing.T) {
	cmd := Cmd()

	assert.Equal(t, features.GateWorkloadAlpha, cmd.Annotations[features.AnnotationKey])
	assert.Contains(t, cmd.Aliases, "pool")
}

func TestGet_ReadsThePool(t *testing.T) {
	api := serve(t, map[string]answer{"GET " + base: {http.StatusOK, pool}})

	stdout, _, err := run(t, "get", wl)
	require.NoError(t, err)

	for _, want := range []string{"org-model", "100000", "latency", "ttft 2000ms, itl 30ms", "auto", "manual", "Active", "1667 tokens/s, 64 slots"} {
		assert.Contains(t, stdout, want)
	}

	assert.Equal(t, []request{{method: http.MethodGet, path: base}}, api.sent())
}

func TestGet_JSONIsThePoolUnderOneKey(t *testing.T) {
	serve(t, map[string]answer{"GET " + base: {http.StatusOK, pool}})

	stdout, stderr, err := run(t, "get", wl, "--output-format", "json")
	require.NoError(t, err)
	assert.Empty(t, stderr)

	var doc map[string]map[string]any

	require.NoError(t, json.Unmarshal([]byte(stdout), &doc))
	assert.InDelta(t, 100000, doc["tokenPool"]["tokensPerMinute"], 0)
	assert.Equal(t, "auto", doc["tokenPool"]["concurrencySlots"])
}

// Without an id the workload comes from .datarobot.yaml, as for every
// dr workload leaf.
func TestGet_FallsBackToTheManifest(t *testing.T) {
	dir := project(t)
	api := serve(t, map[string]answer{"GET " + base: {http.StatusOK, pool}})

	_, stderr, err := run(t, "get", "--dir", dir)
	require.NoError(t, err)
	assert.Contains(t, stderr, "Using workload "+wl)
	assert.Equal(t, base, api.sent()[0].path)
}

// The API answers 404 to a caller without a role as it does to a missing
// pool, and the error has to say both, with the server's own sentence.
func TestGet_404SaysWhatItMayMean(t *testing.T) {
	serve(t, map[string]answer{"GET " + base: {http.StatusNotFound, `{"detail":"Workload not found"}`}})

	_, _, err := run(t, "get", wl)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the token pool not found on workload "+wl)
	assert.Contains(t, err.Error(), "no role on that workload")
	assert.Contains(t, err.Error(), "Workload not found")
}

// Other refusals carry the server's sentence as it is.
func TestGet_OtherRefusalsKeepTheServersSentence(t *testing.T) {
	for status, detail := range map[int]string{
		http.StatusForbidden:           "Token Grid is not available for the current user",
		http.StatusConflict:            "The workload's cluster cannot be called for Token Grid",
		http.StatusUnprocessableEntity: "Only an llm workload has a token pool",
		http.StatusBadGateway:          "The workload's cluster did not answer",
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			serve(t, map[string]answer{"GET " + base: {status, `{"detail":"` + detail + `"}`}})

			_, _, err := run(t, "get", wl)
			require.Error(t, err)
			assert.Contains(t, err.Error(), detail)
			assert.NotContains(t, err.Error(), "not found on workload")
		})
	}
}

// set is a PUT of only the settings given; the rest are left to the API's
// defaults, which is what the listing before the question says.
func TestSet_ListsTheChangesAndAsks(t *testing.T) {
	api := serve(t, map[string]answer{"GET " + base: {http.StatusOK, pool}})

	_, stderr, err := run(t, "set", wl, "--tokens-per-minute", "600000")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "confirmation required")

	for _, want := range []string{
		"tokensPerMinute", "100000", "600000",
		"objective", "balanced (not given: default)",
		"latencyTargets", "ttft 2000ms, itl 30ms", "none (not given: default)",
	} {
		assert.Contains(t, stderr, want)
	}

	assert.NotContains(t, stderr, "concurrencySlots", "auto stays auto, so it is not a change")
	assert.Equal(t, []request{{method: http.MethodGet, path: base}}, api.sent(), "nothing is sent unanswered")
}

func TestSet_YesSendsThePut(t *testing.T) {
	api := serve(t, map[string]answer{
		"GET " + base: {http.StatusOK, pool},
		"PUT " + base: {http.StatusOK, pool},
	})

	_, stderr, err := run(t, "set", wl, "--tokens-per-minute", "600000", "--objective", "latency",
		"--ttft-ms", "1500", "--requests-per-minute", "none", "--yes")
	require.NoError(t, err)
	assert.Contains(t, stderr, "Replacing the token pool's settings changes", "--yes skips the question, not the list")

	sent := api.sent()
	require.Len(t, sent, 2)
	assert.Equal(t, http.MethodPut, sent[1].method)
	assert.Equal(t, obj(t, `{"tokensPerMinute":600000,"objective":"latency","latencyTargets":{"ttftMs":1500},"requestsPerMinute":null}`),
		sent[1].body)
}

// A pool that does not exist yet has nothing to reset, so it is created
// without a question.
func TestSet_CreatesANewPoolWithoutAsking(t *testing.T) {
	api := serve(t, map[string]answer{
		"GET " + base: {http.StatusNotFound, `{"detail":"Token pool not found"}`},
		"PUT " + base: {http.StatusCreated, pool},
	})

	_, _, err := run(t, "set", wl)
	require.NoError(t, err)

	sent := api.sent()
	require.Len(t, sent, 2)
	assert.Equal(t, http.MethodPut, sent[1].method)
	assert.Equal(t, obj(t, `{}`), sent[1].body)
}

// A PUT that changes nothing is sent without a question.
func TestSet_NoChangeNeedsNoQuestion(t *testing.T) {
	api := serve(t, map[string]answer{
		"GET " + base: {http.StatusOK, pool},
		"PUT " + base: {http.StatusOK, pool},
	})

	_, _, err := run(t, "set", wl, "--tokens-per-minute", "100000", "--objective", "latency",
		"--ttft-ms", "2000", "--itl-ms", "30")
	require.NoError(t, err)
	assert.Len(t, api.sent(), 2)
}

// A change refused for want of the admin role is a 404 too, and says so.
func TestSet_404SaysOnlyAnAdminChangesIt(t *testing.T) {
	serve(t, map[string]answer{
		"GET " + base: {http.StatusOK, pool},
		"PUT " + base: {http.StatusNotFound, `{"detail":"Workload not found"}`},
	})

	_, _, err := run(t, "set", wl, "--tokens-per-minute", "100000", "--objective", "latency",
		"--ttft-ms", "2000", "--itl-ms", "30")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a system admin")
}

func TestSet_RefusesABadValueBeforeSending(t *testing.T) {
	for _, args := range [][]string{
		{"--tokens-per-minute", "lots"},
		{"--tokens-per-minute", "0"},
		{"--objective", "speed"},
		{"--concurrency-slots", "-1"},
		{"--ttft-ms", "0"},
	} {
		api := serve(t, nil)

		_, _, err := run(t, append([]string{"set", wl}, args...)...)
		require.Error(t, err, args)
		assert.Empty(t, api.sent(), args)
	}
}

// update is a PATCH of only the settings given, and null where asked.
func TestUpdate_PatchesOnlyTheSettingsGiven(t *testing.T) {
	api := serve(t, map[string]answer{"PATCH " + base: {http.StatusOK, pool}})

	_, _, err := run(t, "update", wl, "--concurrency-slots", "32", "--clear-latency-targets")
	require.NoError(t, err)

	assert.Equal(t, []request{{
		method: http.MethodPatch, path: base,
		body: obj(t, `{"concurrencySlots":32,"latencyTargets":null}`),
	}}, api.sent())
}

func TestUpdate_NeedsAChange(t *testing.T) {
	api := serve(t, nil)

	_, _, err := run(t, "update", wl)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nothing to update")
	assert.Empty(t, api.sent())
}

func TestUpdate_ClearAndSetLatencyAreExclusive(t *testing.T) {
	serve(t, nil)

	_, _, err := run(t, "update", wl, "--ttft-ms", "100", "--clear-latency-targets")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--clear-latency-targets")
}

func TestDelete_AsksAndThenDeletes(t *testing.T) {
	api := serve(t, map[string]answer{"DELETE " + base: {http.StatusNoContent, ""}})

	_, _, err := run(t, "delete", wl)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "confirmation required")
	assert.Empty(t, api.sent())

	stdout, _, err := run(t, "delete", wl, "--yes")
	require.NoError(t, err)
	assert.Contains(t, stdout, "Deleted the token pool of workload "+wl)
	assert.Equal(t, []request{{method: http.MethodDelete, path: base}}, api.sent())
}

// As for `dr workload delete`, the environment variable is no consent to
// delete something only the manifest named.
func TestDelete_ManifestTargetNeedsAnExplicitYes(t *testing.T) {
	dir := project(t)
	api := serve(t, nil)

	t.Setenv("DATAROBOT_CLI_NON_INTERACTIVE", "1")

	_, _, err := run(t, "delete", "--dir", dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pass --yes")
	assert.Empty(t, api.sent())
}

// A size left out of set becomes auto, which keeps the pool's size, so the
// listing does not call it a reset to some other number.
func TestSet_AutoKeepsTheCurrentSize(t *testing.T) {
	sized := `{"tokensPerMinute":100000,"objective":"balanced","concurrencySlots":64}`
	serve(t, map[string]answer{"GET " + base: {http.StatusOK, sized}})

	_, stderr, err := run(t, "set", wl)
	require.Error(t, err)
	assert.Contains(t, stderr, "auto (not given: keeps the current size)")
}

// Under JSON nothing can be asked: without --yes a change is refused with
// stderr left clear, and with it stdout is the one document.
func TestSet_JSON(t *testing.T) {
	api := serve(t, map[string]answer{
		"GET " + base: {http.StatusOK, pool},
		"PUT " + base: {http.StatusOK, pool},
	})

	_, stderr, err := run(t, "set", wl, "--tokens-per-minute", "600000", "--output-format", "json")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot ask for confirmation")
	assert.NotContains(t, stderr, "Replacing", "the change list stays off stderr under JSON")
	assert.Len(t, api.sent(), 1, "nothing is sent unanswered")

	stdout, stderr, err := run(t, "set", wl, "--tokens-per-minute", "600000", "--output-format", "json", "--yes")
	require.NoError(t, err)
	assert.Empty(t, stderr)

	var doc map[string]map[string]any

	require.NoError(t, json.Unmarshal([]byte(stdout), &doc))
	assert.Contains(t, doc, "tokenPool")
}
