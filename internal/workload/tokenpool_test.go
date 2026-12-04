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

package workload

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/datarobot/cli/internal/drapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every Token Grid call, by method and route: the routes take no trailing
// slash, and a reservation name or user id stays one path segment.
func TestTokenPool_MethodsAndRoutes(t *testing.T) {
	const pool = "/api/v2/workloads/wl-1/tokenPool"

	cases := []struct {
		name   string
		method string
		path   string
		answer string
		call   func() error
	}{
		{"get pool", http.MethodGet, pool, `{}`, func() error { _, err := GetTokenPool("wl-1"); return err }},
		{"put pool", http.MethodPut, pool, `{}`, func() error { _, err := PutTokenPool("wl-1", map[string]any{}); return err }},
		{"patch pool", http.MethodPatch, pool, `{}`, func() error { _, err := UpdateTokenPool("wl-1", map[string]any{"objective": "latency"}); return err }},
		{"delete pool", http.MethodDelete, pool, ``, func() error { return DeleteTokenPool("wl-1") }},
		{"auto-size pool", http.MethodPost, pool + "/autoSize", `{}`, func() error { _, err := AutoSizeTokenPool("wl-1"); return err }},
		{"list reservations", http.MethodGet, pool + "/reservations", `{"count":0,"data":[]}`, func() error { _, err := ListTokenReservations("wl-1"); return err }},
		{"get reservation", http.MethodGet, pool + "/reservations/a%2Fb", `{"name":"a/b"}`, func() error { _, err := GetTokenReservation("wl-1", "a/b"); return err }},
		{"create reservation", http.MethodPost, pool + "/reservations", `{"name":"r"}`, func() error { _, err := CreateTokenReservation("wl-1", map[string]any{"name": "r"}); return err }},
		{"patch reservation", http.MethodPatch, pool + "/reservations/r", `{"name":"r"}`, func() error { _, err := UpdateTokenReservation("wl-1", "r", map[string]any{"window": nil}); return err }},
		{"delete reservation", http.MethodDelete, pool + "/reservations/r", ``, func() error { return DeleteTokenReservation("wl-1", "r") }},
		{"list entitlements", http.MethodGet, pool + "/entitlements", `{"count":0,"data":[]}`, func() error { _, err := ListTokenEntitlements("wl-1"); return err }},
		{"get entitlement", http.MethodGet, pool + "/entitlements/u-1", `{"userId":"u-1"}`, func() error { _, err := GetTokenEntitlement("wl-1", "u-1"); return err }},
		{"create entitlement", http.MethodPost, pool + "/entitlements", `{"userId":"u-1"}`, func() error { _, err := CreateTokenEntitlement("wl-1", map[string]any{"userId": "u-1"}); return err }},
		{"patch entitlement", http.MethodPatch, pool + "/entitlements/u-1", `{"userId":"u-1"}`, func() error {
			_, err := UpdateTokenEntitlement("wl-1", "u-1", map[string]any{"concurrency": nil})
			return err
		}},
		{"delete entitlement", http.MethodDelete, pool + "/entitlements/u-1", ``, func() error { return DeleteTokenEntitlement("wl-1", "u-1") }},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			serveAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, c.method, r.Method)
				assert.Equal(t, c.path, r.URL.EscapedPath())

				if c.answer == "" {
					w.WriteHeader(http.StatusNoContent)

					return
				}

				if c.method == http.MethodPost {
					w.WriteHeader(http.StatusCreated)
				}

				fmt.Fprint(w, c.answer)
			}))

			require.NoError(t, c.call())
		})
	}
}

// An auto-size sends an empty object and decodes the pool it answers with.
func TestAutoSizeTokenPool_SendsAnEmptyBody(t *testing.T) {
	serveAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{}`, string(raw))
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"sizing":{"source":"estimate","calibrationId":null},"status":{"phase":"Pending"}}`)
	}))

	pool, err := AutoSizeTokenPool("wl-1")
	require.NoError(t, err)
	assert.Equal(t, "estimate", pool.Sizing.Source)
	assert.Equal(t, "Pending", *pool.Status.Phase)
}

// The wait reads the pool until done says so, and hands back the last read.
func TestWaitForTokenPool_StopsWhenDone(t *testing.T) {
	calls := 0

	serveAPI(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++

		source := "estimate"
		if calls >= 3 {
			source = "calibration"
		}

		fmt.Fprint(w, `{"sizing":{"source":"`+source+`"}}`)
	}))

	pool, err := WaitForTokenPool(context.Background(), "wl-1", time.Millisecond, time.Minute, func(p *TokenPool) bool {
		return p.Sizing.Source == "calibration"
	})
	require.NoError(t, err)
	assert.Equal(t, "calibration", pool.Sizing.Source)
	assert.Equal(t, 3, calls)
}

// A null in a PATCH body is sent as null, which is how the API reads
// "remove this" or "back to the default".
func TestUpdateTokenEntitlement_SendsNull(t *testing.T) {
	serveAPI(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.JSONEq(t, `{"concurrency":null}`, string(raw))
		fmt.Fprint(w, `{"userId":"u-1"}`)
	}))

	_, err := UpdateTokenEntitlement("wl-1", "u-1", map[string]any{"concurrency": nil})
	require.NoError(t, err)
}

// A number or "auto" both decode, and the status the cluster reports comes
// through.
func TestGetTokenPool_DecodesASizeOfEitherShape(t *testing.T) {
	serveAPI(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"tokensPerMinute":600000,"concurrencySlots":"auto","objective":"balanced",
		  "status":{"phase":"Active","reservedTokensPerMinute":30000}}`)
	}))

	pool, err := GetTokenPool("wl-1")
	require.NoError(t, err)
	assert.InDelta(t, 600000, pool.TokensPerMinute, 0)
	assert.Equal(t, "auto", pool.ConcurrencySlots)
	require.NotNil(t, pool.Status)
	assert.Equal(t, int64(30000), *pool.Status.ReservedTokensPerMinute)
}

// The Workload API's {"detail": ...} becomes the message, and the status code
// stays readable with errors.As, on reads and writes alike.
func TestTokenPool_ErrorsCarryTheDetail(t *testing.T) {
	serveAPI(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		fmt.Fprint(w, `{"detail":"The reservation named is not active yet"}`)
	}))

	for name, call := range map[string]func() error{
		"get":    func() error { _, err := GetTokenPool("wl-1"); return err },
		"put":    func() error { _, err := PutTokenPool("wl-1", map[string]any{}); return err },
		"post":   func() error { _, err := CreateTokenEntitlement("wl-1", map[string]any{}); return err },
		"delete": func() error { return DeleteTokenPool("wl-1") },
	} {
		err := call()
		require.Error(t, err, name)

		var httpErr *drapi.HTTPError

		require.ErrorAs(t, err, &httpErr, name)
		assert.Equal(t, http.StatusConflict, httpErr.StatusCode, name)
		assert.Equal(t, "The reservation named is not active yet", httpErr.Detail, name)
	}
}

func TestListTokenReservations_DecodesTheRows(t *testing.T) {
	serveAPI(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, `{"count":1,"data":[{"name":"r","members":{"userIds":["u-1"]},"window":{"start":null,"end":"2026-01-09T17:00:00Z"}}]}`)
	}))

	list, err := ListTokenReservations("wl-1")
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, []string{"u-1"}, list[0].Members.UserIDs)
	assert.Nil(t, list[0].Window.Start)

	out, err := json.Marshal(list[0].Window)
	require.NoError(t, err)
	assert.JSONEq(t, `{"start":null,"end":"2026-01-09T17:00:00Z"}`, string(out), "a null bound survives the round trip")
}
