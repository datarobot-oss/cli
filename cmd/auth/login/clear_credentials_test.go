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

package login

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/datarobot/cli/internal/cli"
	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

// recordingHydra serves OIDC discovery and an authorization endpoint that
// records the client_id of each request, then refuses it with access_denied.
// The refusal ends the sign-in at its pre-flight check, so a test learns which
// client `dr auth login` used without a browser or a callback.
type recordingHydra struct {
	*httptest.Server

	mu      sync.Mutex
	clients []string
}

func newRecordingHydra(t *testing.T) *recordingHydra {
	t.Helper()

	hydra := &recordingHydra{}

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

	hydra.Server = httptest.NewServer(mux)
	t.Cleanup(hydra.Close)

	return hydra
}

// authRequestClients returns the client_id of each authorization request seen.
func (h *recordingHydra) authRequestClients() []string {
	h.mu.Lock()
	defer h.mu.Unlock()

	return append([]string(nil), h.clients...)
}

// TestRunE_OAuthReusesStoredClient pins the order in RunE: the client is read
// from the stored session BEFORE the credentials are cleared. Cleared first,
// `dr auth login --oauth` without --oauth-client-id loses the profile's client
// and signs in as the default dr-cli.
func TestRunE_OAuthReusesStoredClient(t *testing.T) {
	cmd := newLoginCmd(t, "5s")
	hydra := newRecordingHydra(t)

	viperx.Set(config.DataRobotURL, hydra.URL+"/api/v2")
	config.SetOAuthSession("acme-cli", hydra.URL+"/oauth2/token", &oauth2.Token{
		AccessToken:  "access-1",
		RefreshToken: "refresh-1",
		Expiry:       time.Now().Add(time.Hour),
	})

	require.NoError(t, cmd.Flags().Set("oauth", "true"))

	err := RunE(cmd, nil)

	require.ErrorIs(t, err, cli.ErrSilent, "the refused sign-in is reported, not returned raw")
	assert.Equal(t, []string{"acme-cli"}, hydra.authRequestClients(), "login reuses the profile's client")
}

// TestRunE_APIKeyLoginClearsOnlyTheToken pins that an API-key login still
// drops just the old token before the new sign-in: nothing else, the endpoint
// included, is touched.
func TestRunE_APIKeyLoginClearsOnlyTheToken(t *testing.T) {
	cmd := newLoginCmd(t, "50ms")

	viperx.Set(config.DataRobotAPIKey, "old-token")

	// The dead endpoint times the sign-in out; only the in-memory state matters.
	require.ErrorIs(t, RunE(cmd, nil), cli.ErrSilent)

	assert.Empty(t, viperx.GetString(config.DataRobotAPIKey), "the old token is cleared")
	assert.Equal(t, "https://nonexistent.invalid", viperx.GetString(config.DataRobotURL), "the endpoint is kept")

	for _, key := range config.OAuthKeys {
		assert.Empty(t, viperx.GetString(key), "an API-key login gains no %s", key)
	}
}
