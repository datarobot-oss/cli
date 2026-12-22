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
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/features"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeHydra serves OIDC discovery, an authorization endpoint that knows only
// client "acme-cli", and a token endpoint that redeems code "code-1" for the
// PKCE challenge it is told about.
type fakeHydra struct {
	*httptest.Server
	challenge string
}

func newFakeHydra(t *testing.T) *fakeHydra {
	t.Helper()

	viperx.Reset()
	t.Cleanup(viperx.Reset)

	hydra := &fakeHydra{}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"authorization_endpoint": hydra.URL + "/oauth2/auth",
			"token_endpoint":         hydra.URL + "/oauth2/token",
		})
	})
	mux.HandleFunc("/oauth2/auth", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("client_id") != "acme-cli" {
			http.Redirect(w, r, "/oauth2/fallbacks/error?error=invalid_client", http.StatusFound)

			return
		}

		http.Redirect(w, r, "/login?login_challenge=c", http.StatusFound)
	})
	mux.HandleFunc("/oauth2/token", func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, r.ParseForm())

		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))

		if r.PostForm.Get("grant_type") != "authorization_code" || r.PostForm.Get("code") != "code-1" ||
			r.PostForm.Get("client_id") != "acme-cli" ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != hydra.challenge {
			w.WriteHeader(http.StatusBadRequest)

			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"access-1","refresh_token":"refresh-1","expires_in":3600}`))
	})

	hydra.Server = httptest.NewServer(mux)
	t.Cleanup(hydra.Close)

	return hydra
}

// startTestLogin starts a sign-in and returns it with its authorization URL's query.
func startTestLogin(t *testing.T, hydra *fakeHydra) (*oauthLogin, url.Values) {
	t.Helper()

	login, err := startOAuthLogin(context.Background(), hydra.URL, "acme-cli")
	require.NoError(t, err)

	t.Cleanup(func() { _ = login.flow.Close() })

	authURL, err := url.Parse(login.flow.AuthURL())
	require.NoError(t, err)

	query := authURL.Query()
	hydra.challenge = query.Get("code_challenge")

	return login, query
}

// redirect plays the browser following the authorization server's redirect.
// It returns the status, or 0 when the request failed.
func redirect(redirectURI string, query url.Values) int {
	resp, err := http.Get(redirectURI + "?" + query.Encode()) //nolint:noctx
	if err != nil {
		return 0
	}

	_ = resp.Body.Close()

	return resp.StatusCode
}

func TestOAuthLogin_SignsInWithPKCE(t *testing.T) {
	hydra := newFakeHydra(t)
	login, query := startTestLogin(t, hydra)

	assert.Equal(t, "code", query.Get("response_type"))
	assert.Equal(t, "acme-cli", query.Get("client_id"))
	assert.Equal(t, "S256", query.Get("code_challenge_method"))
	assert.Contains(t, query.Get("scope"), "offline_access")
	assert.Regexp(t, `^http://127\.0\.0\.1:\d+/callback$`, query.Get("redirect_uri"))

	go func() {
		// A request with the wrong state is refused and does not end the wait.
		assert.Equal(t, http.StatusBadRequest,
			redirect(query.Get("redirect_uri"), url.Values{"code": {"forged"}, "state": {"wrong"}}))
		assert.Equal(t, http.StatusOK,
			redirect(query.Get("redirect_uri"), url.Values{"code": {"code-1"}, "state": {query.Get("state")}}))
	}()

	require.NoError(t, login.run(context.Background(), LoginOptions{NoBrowser: true}))

	assert.Equal(t, "access-1", viperx.GetString(config.DataRobotAPIKey))
	assert.Equal(t, "refresh-1", viperx.GetString(config.OAuthRefreshTokenKey))
	assert.Equal(t, "acme-cli", viperx.GetString(config.OAuthClientIDKey))
	assert.Equal(t, hydra.URL+"/oauth2/token", viperx.GetString(config.OAuthTokenEndpointKey))
	assert.True(t, config.OAuthTokenFresh())
}

func TestOAuthLogin_FailedCallbackEndsWait(t *testing.T) {
	for name, tc := range map[string]struct {
		query url.Values
		want  string
	}{
		"refused": {url.Values{"error": {"unauthorized_client"}}, "unauthorized_client"},
		"no code": {url.Values{}, "no code"},
	} {
		t.Run(name, func(t *testing.T) {
			hydra := newFakeHydra(t)
			login, query := startTestLogin(t, hydra)

			tc.query.Set("state", query.Get("state"))

			go redirect(query.Get("redirect_uri"), tc.query)

			err := login.run(context.Background(), LoginOptions{NoBrowser: true, Timeout: time.Minute})

			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.False(t, config.IsOAuthSession())
		})
	}
}

func TestOAuthLogin_UnknownClient(t *testing.T) {
	t.Setenv(features.EnvVarName(features.GateOAuthLogin), "true")

	hydra := newFakeHydra(t)

	_, err := startOAuthLogin(context.Background(), hydra.URL, "dr-cli")

	require.Error(t, err)
	assert.Contains(t, err.Error(), `no OAuth client "dr-cli"`)
	assert.Contains(t, err.Error(), "--oauth-client-id")
}

// TestOAuthLogin_UnknownClientGateOff checks the message for a stored session
// whose client the install no longer knows, while the oauth-login gate is off:
// --oauth-client-id is hidden and refused then, so the message must send the
// user to the gate first and to the API-key login as the way out.
func TestOAuthLogin_UnknownClientGateOff(t *testing.T) {
	t.Setenv(features.EnvVarName(features.GateOAuthLogin), "")

	hydra := newFakeHydra(t)

	_, err := startOAuthLogin(context.Background(), hydra.URL, "dr-cli")

	require.Error(t, err)
	assert.Contains(t, err.Error(), `no OAuth client "dr-cli"`)
	assert.Contains(t, err.Error(), "DATAROBOT_CLI_FEATURE_OAUTH_LOGIN=true")
	assert.Contains(t, err.Error(), "dr auth logout")
}

func TestOAuthLogin_NoDiscovery(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	defer server.Close()

	_, err := startOAuthLogin(context.Background(), server.URL, "acme-cli")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "no OAuth sign-in")
}
