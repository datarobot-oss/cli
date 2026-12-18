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

package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/stretchr/testify/assert"
	"golang.org/x/oauth2"
)

// refusingHydra is an OAuth server that records the client_id of every
// authorization request and then refuses it with access_denied. Refusing ends
// the sign-in at the pre-flight check, so a test learns which client the
// sign-in used without a browser or a callback. Its token endpoint always
// answers 401, which sends a stored session to a new sign-in.
type refusingHydra struct {
	*httptest.Server

	mu      sync.Mutex
	clients []string
}

func newRefusingHydra(t *testing.T) *refusingHydra {
	t.Helper()

	hydra := &refusingHydra{}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"authorization_endpoint": hydra.URL + "/oauth2/auth",
			"token_endpoint":         hydra.URL + "/oauth2/token",
		})
	})
	mux.HandleFunc("/oauth2/auth", func(w http.ResponseWriter, r *http.Request) {
		hydra.mu.Lock()
		hydra.clients = append(hydra.clients, r.URL.Query().Get("client_id"))
		hydra.mu.Unlock()

		http.Redirect(w, r, "/refused?error=access_denied", http.StatusFound)
	})
	mux.HandleFunc("/oauth2/token", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})

	hydra.Server = httptest.NewServer(mux)
	t.Cleanup(hydra.Close)

	return hydra
}

// authRequestClients returns the client_id of each authorization request seen.
func (h *refusingHydra) authRequestClients() []string {
	h.mu.Lock()
	defer h.mu.Unlock()

	return append([]string(nil), h.clients...)
}

// TestEnsureAuthenticated_OAuthProfileReauthsAsStoredClient pins the order of
// the re-auth path: the OAuth client is read from the stored session BEFORE the
// credentials are cleared. Cleared first, IsOAuthSession is false, the client
// reads as "" and an OAuth profile silently falls back to an API key.
func TestEnsureAuthenticated_OAuthProfileReauthsAsStoredClient(t *testing.T) {
	_, cleanup := setupTestEnvironment(t)
	defer cleanup()

	hydra := newRefusingHydra(t)

	viperx.Set(config.DataRobotURL, hydra.URL+"/api/v2")
	config.SetOAuthSession("acme-cli", hydra.URL+"/oauth2/token", &oauth2.Token{
		AccessToken:  "stale-access",
		RefreshToken: "stale-refresh",
		Expiry:       time.Now().Add(-time.Hour),
	})

	// An API-key fallback must fail the test, not hang on a browser.
	apiKeyAsked := false
	APIKeyCallbackFunc = func(_ context.Context, _ string, _ LoginOptions) (string, error) {
		apiKeyAsked = true

		return "", assert.AnError
	}

	_, _ = captureStdoutStderr(t, func() {
		assert.False(t, EnsureAuthenticated(context.Background()), "the refused sign-in fails the gate")
	})

	assert.False(t, apiKeyAsked, "an OAuth profile must not fall back to the API-key flow")
	assert.Equal(t, []string{"acme-cli"}, hydra.authRequestClients(), "re-auth signs in as the stored client")
}

// TestEnsureAuthenticated_APIKeyReauthClearsOnlyTheToken pins that an API-key
// profile is unchanged by the re-auth clear: the rejected token is dropped and
// nothing else, the endpoint included, is touched.
func TestEnsureAuthenticated_APIKeyReauthClearsOnlyTheToken(t *testing.T) {
	server, cleanup := setupTestEnvironment(t)
	defer cleanup()

	os.Unsetenv("DATAROBOT_API_TOKEN")
	viperx.Set(config.DataRobotAPIKey, "expired-token")

	APIKeyCallbackFunc = func(_ context.Context, _ string, _ LoginOptions) (string, error) {
		return "", assert.AnError
	}

	_, _ = captureStdoutStderr(t, func() {
		assert.False(t, EnsureAuthenticated(context.Background()))
	})

	assert.Empty(t, viperx.GetString(config.DataRobotAPIKey), "the rejected token is cleared")
	assert.Equal(t, server.URL+"/api/v2", viperx.GetString(config.DataRobotURL), "the endpoint is kept")

	for _, key := range config.OAuthKeys {
		assert.Empty(t, viperx.GetString(key), "an API-key profile gains no %s", key)
	}
}
