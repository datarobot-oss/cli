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
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/datarobot/cli/internal/features"
	"github.com/datarobot/cli/internal/workload"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// measured is GET /settings/ for an llm workload whose pool was measured,
// with the platform's own answers beside what was asked for.
const measured = `{"runtime": {
  "workers": {"resourceBundles": ["gpu-l4"], "resolvedBundle": {"id": "gpu-l4"}},
  "tokenGovernance": {"enabled": true, "optimizeFor": "throughput"},
  "resolvedTokenGovernance": {"state": "ready", "maxTokensPer1Minute": 120000,
    "maxRequestsPer1Minute": 160, "maxRequestsInFlight": 32, "saturationFound": false,
    "startedAt": "2026-12-01T10:00:00Z", "finishedAt": "2026-12-01T10:06:00Z"}
}, "replacement": null}`

// plain is GET /settings/ for an llm workload without token governance.
const plain = `{"runtime": {"workers": {"resourceBundles": ["gpu-l4"]}}, "replacement": null}`

// accepted is the PATCH's answer: the replacement carrying the change.
const accepted = `{"id": "rep-1", "workloadId": "` + wl + `", "status": "submitted"}`

// stubSeams makes the rollout guard pass and records nothing else; the
// waits fail the test unless a test stubs them.
func stubSeams(t *testing.T) {
	t.Helper()

	prevGuard, prevRep, prevWl := guardFn, waitReplacementFn, waitWorkloadFn

	t.Cleanup(func() { guardFn, waitReplacementFn, waitWorkloadFn = prevGuard, prevRep, prevWl })

	guardFn = func(string) error { return nil }
	waitReplacementFn = func(context.Context, string, *workload.Replacement, time.Duration, time.Duration,
		func(*workload.Replacement),
	) (*workload.Replacement, error) {
		t.Error("unexpected wait for the replacement")

		return nil, nil
	}
	waitWorkloadFn = func(context.Context, string, workload.Serving, time.Duration, time.Duration,
		func(*workload.Workload),
	) (*workload.Workload, error) {
		t.Error("unexpected wait for the workload")

		return nil, nil
	}
}

func TestCmd_IsGatedAndAliased(t *testing.T) {
	cmd := Cmd()

	assert.Equal(t, features.GateWorkloadAlpha, cmd.Annotations[features.AnnotationKey])
	assert.Contains(t, cmd.Aliases, "pool")

	names := make([]string, 0, len(cmd.Commands()))
	for _, sub := range cmd.Commands() {
		names = append(names, sub.Name())
	}

	assert.ElementsMatch(t, []string{"get", "set", "auto-size", "disable"}, names)
}

func TestGet_ShowsRequestAndMeasurement(t *testing.T) {
	api := serve(t, map[string]answer{"GET " + settings: {http.StatusOK, measured}})

	stdout, _, err := run(t, "get", wl)
	require.NoError(t, err)

	for _, want := range []string{
		"tokenGovernance.enabled", "true",
		"tokenGovernance.optimizeFor", "throughput",
		"resolvedTokenGovernance.state", "ready",
		"resolvedTokenGovernance.maxTokensPer1Minute", "120000",
		"resolvedTokenGovernance.maxRequestsPer1Minute", "160",
		"resolvedTokenGovernance.maxRequestsInFlight", "32",
		"resolvedTokenGovernance.saturationFound", "false",
		"2026-12-01T10:06:00Z",
	} {
		assert.Contains(t, stdout, want)
	}

	assert.Equal(t, []request{{method: http.MethodGet, path: settings}}, api.requests())
}

func TestGet_JSONIsTheRuntimeFieldsUnderOneKey(t *testing.T) {
	serve(t, map[string]answer{"GET " + settings: {http.StatusOK, measured}})

	stdout, stderr, err := run(t, "get", wl, "--output-format", "json")
	require.NoError(t, err)
	assert.Empty(t, stderr)

	var doc map[string]map[string]any

	require.NoError(t, json.Unmarshal([]byte(stdout), &doc))
	assert.Equal(t, wl, doc["tokenPool"]["workloadId"])
	assert.Equal(t, map[string]any{"enabled": true, "optimizeFor": "throughput"}, doc["tokenPool"]["tokenGovernance"])
	assert.Equal(t, "ready", doc["tokenPool"]["resolvedTokenGovernance"].(map[string]any)["state"])
}

func TestGet_StatedLimits(t *testing.T) {
	serve(t, map[string]answer{"GET " + settings: {http.StatusOK, `{"runtime": {"tokenGovernance":
	  {"enabled": true, "limits": {"maxTokensPer1Minute": 60000, "maxRequestsInFlight": 8}}}}`}})

	stdout, _, err := run(t, "get", wl)
	require.NoError(t, err)

	assert.Contains(t, stdout, "tokenGovernance.limits.maxTokensPer1Minute")
	assert.Contains(t, stdout, "60000")
	assert.Contains(t, stdout, "tokenGovernance.limits.maxRequestsInFlight")
	assert.NotContains(t, stdout, "resolvedTokenGovernance")
}

func TestGet_WithoutGovernance(t *testing.T) {
	serve(t, map[string]answer{"GET " + settings: {http.StatusOK, plain}})

	stdout, _, err := run(t, "get", wl)
	require.NoError(t, err)
	assert.Contains(t, stdout, "Workload "+wl+" has no token governance.")
}

func TestGet_NamesARolloutInFlight(t *testing.T) {
	serve(t, map[string]answer{"GET " + settings: {
		http.StatusOK,
		`{"runtime": {"tokenGovernance": {"enabled": true}}, "replacement": {"id": "rep-9", "status": "running"}}`,
	}})

	stdout, _, err := run(t, "get", wl)
	require.NoError(t, err)
	assert.Contains(t, stdout, "A settings change is being rolled out: replacement rep-9 (running)")
}

// Without an id the workload comes from .datarobot.yaml, as for every
// dr workload leaf.
func TestGet_FallsBackToTheManifest(t *testing.T) {
	dir := project(t)
	api := serve(t, map[string]answer{"GET " + settings: {http.StatusOK, plain}})

	_, stderr, err := run(t, "get", "--dir", dir)
	require.NoError(t, err)
	assert.Contains(t, stderr, "Using workload "+wl)
	assert.Equal(t, settings, api.requests()[0].path)
}

// Each change reads the runtime and sends it back whole, with
// tokenGovernance replaced and the platform's own answers left out.
func TestChanges_SendTheWholeRuntimeWithTokenGovernance(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		governance string
	}{
		{
			"set, required limit only",
			[]string{"set", wl, "--max-tokens-per-1-minute", "600000"},
			`{"enabled": true, "limits": {"maxTokensPer1Minute": 600000}}`,
		},
		{"set, every limit", []string{
			"set", wl, "--max-tokens-per-1-minute", "600000", "--max-requests-per-1-minute", "800",
			"--max-tokens-per-1-day", "500000000", "--max-requests-per-1-day", "1000000", "--max-requests-in-flight", "32",
		}, `{"enabled": true, "limits": {"maxTokensPer1Minute": 600000, "maxRequestsPer1Minute": 800,
		  "maxTokensPer1Day": 500000000, "maxRequestsPer1Day": 1000000, "maxRequestsInFlight": 32}}`},
		{"auto-size", []string{"auto-size", wl}, `{"enabled": true, "optimizeFor": "throughput"}`},
		{"disable", []string{"disable", wl}, `{"enabled": false}`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubSeams(t)

			api := serve(t, map[string]answer{
				"GET " + settings:   {http.StatusOK, measured},
				"PATCH " + settings: {http.StatusAccepted, accepted},
			})

			stdout, stderr, err := run(t, append(tc.args, "--yes")...)
			require.NoError(t, err)

			assert.Contains(t, stdout, "Token governance change requested for workload "+wl+" (replacement rep-1)")
			assert.Contains(t, stderr, "rolls the workload's containers")
			assert.Contains(t, stderr, "dr workload token-pool get "+wl)

			calls := api.requests()
			require.Len(t, calls, 2)
			assert.Equal(t, request{method: http.MethodGet, path: settings}, calls[0])
			assert.Equal(t, http.MethodPatch, calls[1].method)
			assert.Equal(t, settings, calls[1].path)
			assert.Equal(t, obj(t, `{"runtime": {"workers": {"resourceBundles": ["gpu-l4"]}, "tokenGovernance": `+
				tc.governance+`}}`), calls[1].body)
		})
	}
}

func TestChange_JSONIsWhatWasSent(t *testing.T) {
	stubSeams(t)
	serve(t, map[string]answer{
		"GET " + settings:   {http.StatusOK, plain},
		"PATCH " + settings: {http.StatusAccepted, accepted},
	})

	stdout, stderr, err := run(t, "auto-size", wl, "--yes", "--output-format", "json")
	require.NoError(t, err)
	assert.Empty(t, stderr)

	var doc map[string]map[string]any

	require.NoError(t, json.Unmarshal([]byte(stdout), &doc))
	assert.Equal(t, "requested", doc["tokenPool"]["status"])
	assert.Equal(t, map[string]any{"enabled": true, "optimizeFor": "throughput"}, doc["tokenPool"]["tokenGovernance"])
	assert.Equal(t, "rep-1", doc["tokenPool"]["replacement"].(map[string]any)["id"])
}

// A flag the platform would refuse is refused before anything is sent.
func TestSet_RefusesBadLimitsBeforeSending(t *testing.T) {
	cases := map[string][]string{
		"no required limit":     {"set", wl, "--max-requests-in-flight", "4"},
		"zero required limit":   {"set", wl, "--max-tokens-per-1-minute", "0"},
		"negative other limit":  {"set", wl, "--max-tokens-per-1-minute", "100", "--max-requests-per-1-day", "-1"},
		"removed objective":     {"set", wl, "--max-tokens-per-1-minute", "100", "--objective", "latency"},
		"removed latency flag":  {"set", wl, "--max-tokens-per-1-minute", "100", "--ttft-ms", "2000"},
		"removed size flag":     {"set", wl, "--tokens-per-minute", "100"},
		"auto-size takes no op": {"auto-size", wl, "--objective", "throughput"},
	}

	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			stubSeams(t)

			api := serve(t, map[string]answer{})

			_, _, err := run(t, append(args, "--yes")...)
			require.Error(t, err)
			assert.Empty(t, api.requests())
		})
	}
}

// With no terminal to ask on, a change without --yes sends nothing.
func TestChange_AsksFirst(t *testing.T) {
	stubSeams(t)

	api := serve(t, map[string]answer{})

	_, _, err := run(t, "disable", wl)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "confirmation required")
	assert.Empty(t, api.requests())
}

func TestChange_RefusedWhileARolloutIsInFlight(t *testing.T) {
	stubSeams(t)

	guardFn = func(string) error { return fmt.Errorf("workload %s: %w", wl, workload.ErrReplacementInFlight) }
	api := serve(t, map[string]answer{})

	_, _, err := run(t, "auto-size", wl, "--yes")
	require.ErrorIs(t, err, workload.ErrReplacementInFlight)
	assert.Empty(t, api.requests())
}

// The platform's reason for a refusal, such as a cluster without token
// governance, is the error's.
func TestChange_CarriesThePlatformsReason(t *testing.T) {
	stubSeams(t)
	serve(t, map[string]answer{
		"GET " + settings: {http.StatusOK, plain},
		"PATCH " + settings: {
			http.StatusUnprocessableEntity,
			`{"detail": "runtime.tokenGovernance is not enabled on this cluster (WORKLOAD_TOKEN_GOVERNANCE_ENABLED)."}`,
		},
	})

	_, _, err := run(t, "auto-size", wl, "--yes")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runtime.tokenGovernance is not enabled on this cluster")
}

// stubWait makes the replacement end as status and the workload serve.
func stubWait(t *testing.T, status string) {
	t.Helper()

	waitReplacementFn = func(_ context.Context, _ string, started *workload.Replacement, _ time.Duration, _ time.Duration,
		onTick func(*workload.Replacement),
	) (*workload.Replacement, error) {
		final := *started
		final.Status = status

		onTick(&final)

		if workload.IsFailedReplacementStatus(status) {
			return &final, fmt.Errorf("replacement %s ended as %s", final.ID, status)
		}

		return &final, nil
	}
	waitWorkloadFn = func(context.Context, string, workload.Serving, time.Duration, time.Duration,
		func(*workload.Workload),
	) (*workload.Workload, error) {
		return &workload.Workload{}, nil
	}
}

func TestChange_WaitPrintsTheMeasurement(t *testing.T) {
	stubSeams(t)
	stubWait(t, workload.ReplacementStatusCompleted)
	serveSeq(t, map[string]answer{"PATCH " + settings: {http.StatusAccepted, accepted}},
		map[string][]answer{"GET " + settings: {{http.StatusOK, plain}, {http.StatusOK, measured}}})

	stdout, stderr, err := run(t, "auto-size", wl, "--yes", "--wait")
	require.NoError(t, err)

	assert.Contains(t, stderr, "Replacement rep-1: completed")
	assert.Contains(t, stdout, "Token governance applied; workload "+wl+" is running with it (replacement rep-1).")
	assert.Contains(t, stdout, "120000")
}

func TestChange_WaitReportsAFailedMeasurement(t *testing.T) {
	stubSeams(t)
	stubWait(t, workload.ReplacementStatusCompleted)
	serveSeq(t, map[string]answer{"PATCH " + settings: {http.StatusAccepted, accepted}},
		map[string][]answer{"GET " + settings: {{http.StatusOK, plain}, {http.StatusOK, `{"runtime": {
		  "tokenGovernance": {"enabled": true, "optimizeFor": "throughput"},
		  "resolvedTokenGovernance": {"state": "failed", "reason": "the model did not answer"}}}`}}})

	_, _, err := run(t, "auto-size", wl, "--yes", "--wait")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the model did not answer")
}

func TestChange_WaitReportsAFailedRollout(t *testing.T) {
	stubSeams(t)
	stubWait(t, "failed")
	serve(t, map[string]answer{
		"GET " + settings:   {http.StatusOK, plain},
		"PATCH " + settings: {http.StatusAccepted, accepted},
	})

	_, _, err := run(t, "set", wl, "--max-tokens-per-1-minute", "1000", "--yes", "--wait")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "still runs with the runtime it had")
}

// The governance read back after the rollout must be what was sent: a server
// that dropped the field, or kept another, is an error naming the workload.
func TestChange_WaitChecksTheGovernanceReadBack(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		status   string
		readBack string
		wantErr  string
		wantOut  string
	}{
		{
			"field dropped",
			[]string{"auto-size", wl},
			workload.ReplacementStatusCompleted, plain,
			"does not run with the token governance sent (none)", "",
		},
		{
			"other target kept",
			[]string{"set", wl, "--max-tokens-per-1-minute", "600000"},
			workload.ReplacementStatusCompleted, measured, "does not run with the token governance sent", "",
		},
		{
			"other limit",
			[]string{"set", wl, "--max-tokens-per-1-minute", "600000"},
			workload.ReplacementStatusCompleted,
			`{"runtime": {"tokenGovernance": {"enabled": true, "limits": {"maxTokensPer1Minute": 1000}}}}`,
			"does not run with the token governance sent", "",
		},
		{
			"derived limit filled in",
			[]string{"set", wl, "--max-tokens-per-1-minute", "600000"},
			workload.ReplacementStatusCompleted,
			`{"runtime": {"tokenGovernance": {"enabled": true, "limits": {"maxTokensPer1Minute": 600000,
			  "maxRequestsPer1Minute": 800}}}}`,
			"", "Token governance applied; workload " + wl + " is running with it (replacement rep-1).",
		},
		{
			"no final status",
			[]string{"disable", wl},
			"submitted", `{"runtime": {"tokenGovernance": {"enabled": false}}}`,
			"", "Workload " + wl + " is running with the token governance sent; the platform reported no final " +
				"status for the replacement (replacement rep-1).",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubSeams(t)
			stubWait(t, tc.status)
			serveSeq(t, map[string]answer{"PATCH " + settings: {http.StatusAccepted, accepted}},
				map[string][]answer{"GET " + settings: {{http.StatusOK, plain}, {http.StatusOK, tc.readBack}}})

			stdout, _, err := run(t, append(tc.args, "--yes", "--wait")...)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				assert.Contains(t, err.Error(), wl)
				assert.NotContains(t, stdout, "applied")

				return
			}

			require.NoError(t, err)
			assert.Contains(t, stdout, tc.wantOut)
			assert.NotContains(t, stdout, "Compare")
		})
	}
}

func TestMatches(t *testing.T) {
	throughput, other := workload.OptimizeForThroughput, "latency"
	n, m := int64(32), int64(8)

	limits := func(tpm int64, inFlight *int64) *workload.TokenLimits {
		return &workload.TokenLimits{MaxTokensPer1Minute: tpm, MaxRequestsInFlight: inFlight}
	}

	cases := []struct {
		name string
		spec workload.TokenGovernance
		got  *workload.TokenGovernance
		want bool
	}{
		{"nothing read back on disable", workload.TokenGovernance{Enabled: false}, nil, true},
		{"nothing read back on enable", workload.TokenGovernance{Enabled: true}, nil, false},
		{"disabled", workload.TokenGovernance{Enabled: false}, &workload.TokenGovernance{Enabled: false}, true},
		{"still enabled", workload.TokenGovernance{Enabled: false}, &workload.TokenGovernance{Enabled: true}, false},
		{
			"measured",
			workload.TokenGovernance{Enabled: true, OptimizeFor: &throughput},
			&workload.TokenGovernance{Enabled: true, OptimizeFor: &throughput}, true,
		},
		{
			"other target",
			workload.TokenGovernance{Enabled: true, OptimizeFor: &throughput},
			&workload.TokenGovernance{Enabled: true, OptimizeFor: &other}, false,
		},
		{
			"limits kept beside a target",
			workload.TokenGovernance{Enabled: true, OptimizeFor: &throughput},
			&workload.TokenGovernance{Enabled: true, OptimizeFor: &throughput, Limits: limits(1, nil)}, false,
		},
		{
			"target not sent filled in",
			workload.TokenGovernance{Enabled: true, Limits: limits(100, nil)},
			&workload.TokenGovernance{Enabled: true, OptimizeFor: &throughput, Limits: limits(100, nil)}, true,
		},
		{
			"stated",
			workload.TokenGovernance{Enabled: true, Limits: limits(100, &n)},
			&workload.TokenGovernance{Enabled: true, Limits: limits(100, &n)}, true,
		},
		{
			"limit not sent filled in",
			workload.TokenGovernance{Enabled: true, Limits: limits(100, nil)},
			&workload.TokenGovernance{Enabled: true, Limits: limits(100, &n)}, true,
		},
		{
			"limit sent dropped",
			workload.TokenGovernance{Enabled: true, Limits: limits(100, &n)},
			&workload.TokenGovernance{Enabled: true, Limits: limits(100, nil)}, false,
		},
		{
			"limit sent changed",
			workload.TokenGovernance{Enabled: true, Limits: limits(100, &n)},
			&workload.TokenGovernance{Enabled: true, Limits: limits(100, &m)}, false,
		},
		{
			"limits dropped",
			workload.TokenGovernance{Enabled: true, Limits: limits(100, nil)},
			&workload.TokenGovernance{Enabled: true}, false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, matches(tc.spec, tc.got))
		})
	}
}
