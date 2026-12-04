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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sizing is a pool whose size came from source, in phase.
func sizing(source, phase string) string {
	return sizingRun(source, phase, "cal-2")
}

func sizingRun(source, phase, calibration string) string {
	return `{"name":"org-model","tokensPerMinute":"auto","objective":"balanced","concurrencySlots":"auto",
  "sizing":{"source":"` + source + `","calibrationId":"` + calibration + `"},"status":{"phase":"` + phase + `"}}`
}

func TestAutoSize_StartsTheRunAndSaysSo(t *testing.T) {
	api := serve(t, map[string]answer{"POST " + base + "/autoSize": {http.StatusAccepted, sizing("estimate", "Pending")}})

	stdout, _, err := run(t, "auto-size", wl)
	require.NoError(t, err)
	assert.Contains(t, stdout, "estimate")
	assert.Contains(t, stdout, "Pending")
	assert.Contains(t, stdout, "Sizing has started")

	assert.Equal(t, []request{{method: http.MethodPost, path: base + "/autoSize", body: obj(t, `{}`)}}, api.sent())
}

func TestAutoSize_JSONIsThePoolAlone(t *testing.T) {
	serve(t, map[string]answer{"POST " + base + "/autoSize": {http.StatusAccepted, sizing("estimate", "Pending")}})

	stdout, stderr, err := run(t, "auto-size", wl, "--output-format", "json")
	require.NoError(t, err)
	assert.Empty(t, stderr)

	var doc map[string]map[string]any

	require.NoError(t, json.Unmarshal([]byte(stdout), &doc), "stdout is one JSON document")
	assert.Equal(t, "Pending", doc["tokenPool"]["status"].(map[string]any)["phase"])
}

func TestAutoSize_WaitPollsUntilCalibrated(t *testing.T) {
	api := serveSeq(t, map[string]answer{
		"POST " + base + "/autoSize": {http.StatusAccepted, sizing("estimate", "Pending")},
	}, map[string][]answer{"GET " + base: {
		// Read before the run, then twice still showing the earlier
		// calibration: neither may end the wait.
		{http.StatusOK, sizingRun("calibration", "Active", "cal-1")},
		{http.StatusOK, sizingRun("calibration", "Active", "cal-1")},
		{http.StatusOK, sizing("calibration", "Calibrating")},
		{http.StatusOK, sizing("calibration", "Active")},
	}})

	stdout, _, err := run(t, "auto-size", wl, "--wait", "--poll-interval", "1ms", "--output-format", "json")
	require.NoError(t, err)

	var doc map[string]map[string]any

	require.NoError(t, json.Unmarshal([]byte(stdout), &doc))
	assert.Equal(t, "calibration", doc["tokenPool"]["sizing"].(map[string]any)["source"])
	assert.Equal(t, "Active", doc["tokenPool"]["status"].(map[string]any)["phase"])
	assert.Len(t, api.sent(), 5, "one read, the POST, then three reads")
}

func TestAutoSize_WaitGivesUp(t *testing.T) {
	serve(t, map[string]answer{
		"POST " + base + "/autoSize": {http.StatusAccepted, sizing("estimate", "Pending")},
		"GET " + base:                {http.StatusOK, sizing("estimate", "Pending")},
	})

	_, _, err := run(t, "auto-size", wl, "--wait", "--poll-interval", "1ms", "--poll-timeout", "20ms")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sizing did not finish")
	assert.Contains(t, err.Error(), `phase "pending"`)
	assert.Contains(t, err.Error(), "timeout waiting for workload "+wl)
}

func TestAutoSize_WaitFailsWhenTheRunFails(t *testing.T) {
	serveSeq(t, map[string]answer{
		"POST " + base + "/autoSize": {http.StatusAccepted, sizing("estimate", "Pending")},
	}, map[string][]answer{"GET " + base: {
		{http.StatusOK, sizingRun("estimate", "Active", "cal-1")},
		{http.StatusOK, sizing("estimate", "Failed")},
	}})

	_, _, err := run(t, "auto-size", wl, "--wait", "--poll-interval", "1ms")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sizing failed")
}

// Only a system admin changes a pool, and the API refuses anyone else with
// 404, so the error says both readings.
func TestAutoSize_404SaysWhatItMayMean(t *testing.T) {
	serve(t, map[string]answer{"POST " + base + "/autoSize": {http.StatusNotFound, `{"detail":"Workload not found"}`}})

	_, _, err := run(t, "auto-size", wl)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the token pool not found on workload "+wl)
	assert.Contains(t, err.Error(), "not a system admin")
	assert.Contains(t, err.Error(), "Workload not found")
}
