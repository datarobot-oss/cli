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
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/datarobot/cli/internal/assets"
	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/log"
)

// oauthScope asks for a refresh token (offline_access) next to the access token.
const oauthScope = "openid offline_access"

// oidcConfig holds the endpoints the CLI needs from OIDC discovery.
type oidcConfig struct {
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
}

// discoverOIDC reads host's OIDC discovery document.
func discoverOIDC(ctx context.Context, host string) (oidcConfig, error) {
	var cfg oidcConfig

	discoveryURL := host + "/.well-known/openid-configuration"

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return cfg, err
	}

	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return cfg, err
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return cfg, fmt.Errorf("no OAuth sign-in at %s: HTTP %d", discoveryURL, resp.StatusCode)
	}

	if err := json.NewDecoder(resp.Body).Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("invalid OIDC discovery document at %s: %w", discoveryURL, err)
	}

	if cfg.AuthorizationEndpoint == "" || cfg.TokenEndpoint == "" {
		return cfg, fmt.Errorf("OIDC discovery document at %s lacks an authorization or token endpoint", discoveryURL)
	}

	return cfg, nil
}

// oauthLogin is one OAuth sign-in: authorization code with PKCE (RFC 7636) as
// a public client, redirected to a loopback address on any free port
// (RFC 8252). Hydra accepts any port on a registered loopback redirect URI.
type oauthLogin struct {
	flow          *BrowserFlow
	clientID      string
	tokenEndpoint string
	redirectURI   string
	verifier      string
}

// startOAuthLogin discovers host's endpoints and binds the callback listener.
// The caller must Close the returned flow.
func startOAuthLogin(ctx context.Context, host, clientID string) (*oauthLogin, error) {
	cfg, err := discoverOIDC(ctx, host)
	if err != nil {
		return nil, err
	}

	authURL, err := url.Parse(cfg.AuthorizationEndpoint)
	if err != nil {
		return nil, fmt.Errorf("invalid authorization endpoint %q: %w", cfg.AuthorizationEndpoint, err)
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("failed to bind the sign-in callback: %w", err)
	}

	login := &oauthLogin{
		clientID:      clientID,
		tokenEndpoint: cfg.TokenEndpoint,
		redirectURI:   "http://" + listener.Addr().String() + "/callback",
		verifier:      randomURLSafe(32),
	}

	state := randomURLSafe(16)
	challenge := sha256.Sum256([]byte(login.verifier))

	query := authURL.Query()
	query.Set("response_type", "code")
	query.Set("client_id", clientID)
	query.Set("redirect_uri", login.redirectURI)
	query.Set("scope", oauthScope)
	query.Set("state", state)
	query.Set("code_challenge", base64.RawURLEncoding.EncodeToString(challenge[:]))
	query.Set("code_challenge_method", "S256")
	authURL.RawQuery = query.Encode()

	login.flow = newFlow(listener, authURL.String(), oauthCallback(state))

	return login, nil
}

// run sends the user to the browser, redeems the code and stores the session
// in viper. The caller persists it.
func (l *oauthLogin) run(ctx context.Context, opts LoginOptions) error {
	code, err := runLoginWithFlow(ctx, l.flow, opts)
	if err != nil {
		return err
	}

	tok, err := config.RequestOAuthToken(ctx, l.tokenEndpoint, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {l.redirectURI},
		"client_id":     {l.clientID},
		"code_verifier": {l.verifier},
	})
	if err != nil {
		return fmt.Errorf("failed to redeem the sign-in code: %w", err)
	}

	config.SetOAuthSession(l.clientID, l.tokenEndpoint, tok)

	return nil
}

// RunOAuthLogin signs in to host as the OAuth client clientID and stores the
// session in viper. The caller persists it.
func RunOAuthLogin(ctx context.Context, host, clientID string, opts LoginOptions) error {
	login, err := startOAuthLogin(ctx, host, clientID)
	if err != nil {
		return err
	}

	// Close is detached from ctx: see RunBrowserLoginWith.
	defer func() { //nolint:contextcheck
		if closeErr := login.flow.Close(); closeErr != nil {
			log.Debugf("%v", closeErr)
		}
	}()

	return login.run(ctx, opts)
}

// oauthCallback handles the redirect back from the authorization server. A
// request without the expected state is refused and does not end the wait,
// so a stray or forged request cannot cancel the sign-in.
func oauthCallback(state string) func(*BrowserFlow, http.ResponseWriter, *http.Request) {
	return func(f *BrowserFlow, w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()

		if r.URL.Path != "/callback" || query.Get("state") != state {
			http.Error(w, "unknown sign-in request", http.StatusBadRequest)

			return
		}

		if oauthErr := query.Get("error"); oauthErr != "" {
			http.Error(w, "Sign-in failed: "+oauthErr, http.StatusBadRequest)
			f.fail(fmt.Errorf("sign-in refused: %s %s", oauthErr, query.Get("error_description")))

			return
		}

		code := query.Get("code")
		if code == "" {
			http.Error(w, "sign-in callback has no code", http.StatusBadRequest)
			f.fail(errors.New("sign-in callback has no code"))

			return
		}

		w.Header().Set("Content-Type", "text/html; charset=utf-8")

		if err := assets.Write(w, "templates/success.html"); err != nil {
			log.Debugf("Failed to render auth success page: %v", err)
		}

		f.deliver(code)
	}
}

// randomURLSafe returns n random bytes, base64url-encoded without padding.
func randomURLSafe(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read never fails (Go 1.24+).

	return base64.RawURLEncoding.EncodeToString(b)
}
