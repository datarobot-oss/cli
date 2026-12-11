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
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const entitlement = `{"userId":"` + selfID + `","reservation":null,"serviceClass":"spot","tokensPerMinute":6000,
  "concurrency":null,"requestsPerMinute":null,"overShareLimit":null,"phase":"Active"}`

const entitlements = base + "/entitlements"

func TestEntitlementList_ReadsTheEntitlements(t *testing.T) {
	api := serve(t, map[string]answer{"GET " + entitlements: {http.StatusOK, `{"count":1,"data":[` + entitlement + `]}`}})

	stdout, _, err := run(t, "entitlement", "list", wl)
	require.NoError(t, err)

	for _, want := range []string{selfID, "(pool)", "spot", "6000", "default", "Active"} {
		assert.Contains(t, stdout, want)
	}

	assert.Equal(t, []request{{method: http.MethodGet, path: entitlements}}, api.sent())
}

// With no user, get reads your own entitlement; me resolves to your user id
// wherever a user id is taken, and one argument other than me is the
// workload.
func TestEntitlementGet_ResolvesTheUser(t *testing.T) {
	cases := map[string][]string{
		"no user":            {"entitlement", "get", wl},
		"me":                 {"entitlement", "get", wl, "me"},
		"me with a manifest": {"entitlement", "get", "me", "--dir", "<dir>"},
		"no argument at all": {"entitlement", "get", "--dir", "<dir>"},
	}

	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			dir := project(t)
			api := serve(t, map[string]answer{"GET " + entitlements + "/" + selfID: {http.StatusOK, entitlement}})

			for i, a := range args {
				if a == "<dir>" {
					args[i] = dir
				}
			}

			_, _, err := run(t, args...)
			require.NoError(t, err)
			assert.Equal(t, []request{{method: http.MethodGet, path: entitlements + "/" + selfID}}, api.sent())
		})
	}
}

func TestEntitlementGet_AnotherUser(t *testing.T) {
	api := serve(t, map[string]answer{"GET " + entitlements + "/" + other: {http.StatusOK, entitlement}})

	_, _, err := run(t, "entitlement", "get", wl, other)
	require.NoError(t, err)
	assert.Equal(t, []request{{method: http.MethodGet, path: entitlements + "/" + other}}, api.requests(),
		"a user id given is not looked up")
}

func TestEntitlementGet_404SaysWhatItMayMean(t *testing.T) {
	serve(t, map[string]answer{"GET " + entitlements + "/" + other: {http.StatusNotFound, `{"detail":"Token entitlement not found"}`}})

	_, _, err := run(t, "entitlement", "get", wl, other)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the entitlement of user "+other+" not found on workload "+wl)
	assert.Contains(t, err.Error(), "Token entitlement not found")
}

// A failed lookup of me stops the command before the Token Grid is called.
func TestEntitlementGet_MeLookupFailureStops(t *testing.T) {
	api := serve(t, map[string]answer{"GET /api/v2/account/info/": {http.StatusUnauthorized, `{"message":"bad token"}`}})

	_, _, err := run(t, "entitlement", "get", wl, "me")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "your own user id")
	assert.Empty(t, api.sent())
}

func TestEntitlementCreate_PostsOnlyTheFieldsGiven(t *testing.T) {
	api := serve(t, map[string]answer{"POST " + entitlements: {http.StatusCreated, entitlement}})

	_, _, err := run(t, "entitlement", "create", wl, "me", "--reservation", "launch-team",
		"--service-class", "guaranteed", "--tokens-per-minute", "12000", "--over-share-limit", "1.5")
	require.NoError(t, err)

	assert.Equal(t, []request{{
		method: http.MethodPost, path: entitlements,
		body: obj(t, `{"userId":"`+selfID+`","reservation":"launch-team","serviceClass":"guaranteed",
		  "tokensPerMinute":12000,"overShareLimit":1.5}`),
	}}, api.sent())
}

func TestEntitlementCreate_RefusesBeforeSending(t *testing.T) {
	for _, args := range [][]string{
		{"--service-class", "elastic"},
		{"--over-share-limit", "0.5"},
		{"--concurrency", "many"},
		{"--tokens-per-minute", "0"},
		{"--reservation", ""},
	} {
		api := serve(t, nil)

		_, _, err := run(t, append([]string{"entitlement", "create", wl, other}, args...)...)
		require.Error(t, err, args)
		assert.Empty(t, api.requests(), args)
	}
}

// default sends null, which the API reads as the cluster's default.
func TestEntitlementUpdate_PatchesOnlyTheFieldsGiven(t *testing.T) {
	api := serve(t, map[string]answer{"PATCH " + entitlements + "/" + other: {http.StatusOK, entitlement}})

	_, _, err := run(t, "entitlement", "update", wl, other, "--concurrency", "default", "--requests-per-minute", "120")
	require.NoError(t, err)

	assert.Equal(t, []request{{
		method: http.MethodPatch, path: entitlements + "/" + other,
		body: obj(t, `{"concurrency":null,"requestsPerMinute":120}`),
	}}, api.sent())
}

func TestEntitlementUpdate_NeedsAChange(t *testing.T) {
	api := serve(t, nil)

	_, _, err := run(t, "entitlement", "update", wl, other)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nothing to update")
	assert.Empty(t, api.requests())
}

// A guaranteed entitlement names a reservation and a spot one does not, so
// either flag without the other is refused before anything is sent.
func TestEntitlement_ServiceClassAndReservationGoTogether(t *testing.T) {
	cases := map[string]struct {
		args []string
		want string
	}{
		"guaranteed without a reservation": {
			[]string{"--service-class", "guaranteed"},
			"--service-class guaranteed needs --reservation",
		},
		"a reservation without a class": {
			[]string{"--reservation", "launch-team"},
			"--reservation needs --service-class guaranteed",
		},
		"a reservation with spot": {
			[]string{"--reservation", "launch-team", "--service-class", "spot"},
			"--reservation needs --service-class guaranteed",
		},
		"an empty reservation with guaranteed": {
			[]string{"--reservation", " ", "--service-class", "guaranteed"},
			"--reservation is empty",
		},
	}

	for name, tc := range cases {
		for _, verb := range []string{"create", "update"} {
			t.Run(verb+" "+name, func(t *testing.T) {
				api := serve(t, nil)

				_, _, err := run(t, append([]string{"entitlement", verb, wl, other}, tc.args...)...)
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
				assert.Empty(t, api.requests())
			})
		}
	}
}

func TestEntitlementUpdate_SendsAReservationWithGuaranteed(t *testing.T) {
	api := serve(t, map[string]answer{"PATCH " + entitlements + "/" + other: {http.StatusOK, entitlement}})

	_, _, err := run(t, "entitlement", "update", wl, other, "--service-class", "guaranteed", "--reservation", "launch-team")
	require.NoError(t, err)

	assert.Equal(t, []request{{
		method: http.MethodPatch, path: entitlements + "/" + other,
		body: obj(t, `{"serviceClass":"guaranteed","reservation":"launch-team"}`),
	}}, api.sent())
}

func TestEntitlementDelete_ResolvesMeAndAsks(t *testing.T) {
	api := serve(t, map[string]answer{"DELETE " + entitlements + "/" + selfID: {http.StatusNoContent, ""}})

	_, _, err := run(t, "entitlement", "delete", wl, "me")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "confirmation required")
	assert.Empty(t, api.sent())

	stdout, _, err := run(t, "entitlement", "delete", wl, "me", "--yes")
	require.NoError(t, err)
	assert.Contains(t, stdout, "Revoked the entitlements of user "+selfID)
	assert.Equal(t, []request{{method: http.MethodDelete, path: entitlements + "/" + selfID}}, api.sent())
}

// A non-owner reading another user's entitlement is answered 404, and the
// error says that is the likely reason.
func TestEntitlementGet_404ForAnotherUserNamesTheOwnerRule(t *testing.T) {
	serve(t, map[string]answer{"GET " + entitlements + "/" + other: {http.StatusNotFound, `{"detail":"Token entitlement not found"}`}})

	_, _, err := run(t, "entitlement", "get", wl, other)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "only its owner can read another user's entitlement")
}
