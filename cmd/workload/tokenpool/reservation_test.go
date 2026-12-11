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

const reservation = `{"name":"launch-team","members":{"userIds":["` + selfID + `"]},"tokensPerMinute":30000,
  "requestsPerMinute":null,"window":{"start":null,"end":"2026-01-09T17:00:00Z"},"phase":"Active","reason":"",
  "childPool":"launch-team-pool","boundEntitlements":1}`

const reservations = base + "/reservations"

func TestReservationList_ReadsTheReservations(t *testing.T) {
	api := serve(t, map[string]answer{"GET " + reservations: {http.StatusOK, `{"count":1,"data":[` + reservation + `]}`}})

	stdout, _, err := run(t, "reservation", "list", wl)
	require.NoError(t, err)

	for _, want := range []string{"launch-team", "30000", "now", "2026-01-09T17:00:00Z", "Active"} {
		assert.Contains(t, stdout, want)
	}

	assert.Equal(t, []request{{method: http.MethodGet, path: reservations}}, api.sent())
}

func TestReservationList_EmptyJSONIsAnEmptyList(t *testing.T) {
	serve(t, map[string]answer{"GET " + reservations: {http.StatusOK, `{"count":0,"data":[]}`}})

	stdout, _, err := run(t, "reservation", "list", wl, "--output-format", "json")
	require.NoError(t, err)

	var doc map[string][]any

	require.NoError(t, json.Unmarshal([]byte(stdout), &doc))
	assert.NotNil(t, doc["reservations"])
	assert.Empty(t, doc["reservations"])
}

// With one argument it is the reservation, and the workload comes from the
// manifest; with two, the first is the workload.
func TestReservationGet_ReadsTheArgumentsByCount(t *testing.T) {
	api := serve(t, map[string]answer{"GET " + reservations + "/launch-team": {http.StatusOK, reservation}})

	stdout, _, err := run(t, "reservation", "get", wl, "launch-team")
	require.NoError(t, err)
	assert.Contains(t, stdout, "launch-team-pool")

	dir := project(t)

	_, _, err = run(t, "reservation", "get", "launch-team", "--dir", dir)
	require.NoError(t, err)

	sent := api.sent()
	require.Len(t, sent, 2)
	assert.Equal(t, sent[0], sent[1])
}

func TestReservationGet_404NamesTheReservation(t *testing.T) {
	serve(t, map[string]answer{"GET " + reservations + "/gone": {http.StatusNotFound, `{"detail":"Token reservation not found"}`}})

	_, _, err := run(t, "reservation", "get", wl, "gone")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reservation gone not found on workload "+wl)
}

func TestReservationCreate_PostsTheReservation(t *testing.T) {
	api := serve(t, map[string]answer{"POST " + reservations: {http.StatusCreated, reservation}})

	_, _, err := run(t, "reservation", "create", wl, "launch-team",
		"--member", "me", "--member", other+","+selfID, "--tokens-per-minute", "30000",
		"--requests-per-minute", "50", "--end", "2026-01-09T17:00:00Z")
	require.NoError(t, err)

	assert.Equal(t, []request{{
		method: http.MethodPost, path: reservations,
		body: obj(t, `{"name":"launch-team","members":{"userIds":["`+selfID+`","`+other+`","`+selfID+`"]},
		  "tokensPerMinute":30000,"requestsPerMinute":50,"window":{"end":"2026-01-09T17:00:00Z"}}`),
	}}, api.sent())

	// me is looked up once, however often it is named.
	lookups := len(api.requests()) - len(api.sent())
	assert.Equal(t, 1, lookups)
}

func TestReservationCreate_RefusesBeforeSending(t *testing.T) {
	for _, args := range [][]string{
		{"--tokens-per-minute", "30000"},
		{"--member", "me"},
		{"--member", "me", "--tokens-per-minute", "30000", "--start", "tomorrow"},
	} {
		api := serve(t, nil)

		_, _, err := run(t, append([]string{"reservation", "create", wl, "launch-team"}, args...)...)
		require.Error(t, err, args)
		assert.Empty(t, api.requests(), args)
	}
}

// Only the window can change, and it is sent whole.
func TestReservationUpdate_PatchesTheWindow(t *testing.T) {
	api := serve(t, map[string]answer{"PATCH " + reservations + "/launch-team": {http.StatusOK, reservation}})

	_, _, err := run(t, "reservation", "update", wl, "launch-team", "--start", "2026-01-05T09:00:00+01:00")
	require.NoError(t, err)

	_, _, err = run(t, "reservation", "update", wl, "launch-team", "--clear-window")
	require.NoError(t, err)

	sent := api.sent()
	require.Len(t, sent, 2)
	assert.Equal(t, http.MethodPatch, sent[0].method)
	assert.Equal(t, obj(t, `{"window":{"start":"2026-01-05T09:00:00+01:00"}}`), sent[0].body)
	assert.Equal(t, obj(t, `{"window":null}`), sent[1].body)
}

func TestReservationUpdate_NeedsOneWindowChange(t *testing.T) {
	serve(t, nil)

	_, _, err := run(t, "reservation", "update", wl, "launch-team")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nothing to update")

	_, _, err = run(t, "reservation", "update", wl, "launch-team", "--clear-window", "--end", "2026-01-09T17:00:00Z")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--clear-window")
}

func TestReservationDelete_AsksAndThenDeletes(t *testing.T) {
	api := serve(t, map[string]answer{"DELETE " + reservations + "/launch-team": {http.StatusNoContent, ""}})

	_, _, err := run(t, "reservation", "delete", wl, "launch-team")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "confirmation required")
	assert.Empty(t, api.sent())

	_, _, err = run(t, "reservation", "delete", wl, "launch-team", "--yes")
	require.NoError(t, err)
	assert.Equal(t, []request{{method: http.MethodDelete, path: reservations + "/launch-team"}}, api.sent())
}

// A non-admin's change is answered 404, and the error says why that may be.
func TestReservationDelete_404SaysOnlyAnAdminChangesIt(t *testing.T) {
	serve(t, map[string]answer{"DELETE " + reservations + "/launch-team": {http.StatusNotFound, `{"detail":"Workload not found"}`}})

	_, _, err := run(t, "reservation", "delete", wl, "launch-team", "--yes")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a system admin")
}
