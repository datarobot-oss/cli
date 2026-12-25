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
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/datarobot/cli/internal/assets"
	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/features"
	"github.com/datarobot/cli/internal/log"
	"golang.org/x/oauth2"
)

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

// checkAuthRequest sends authURL once without following the redirect, so a
// request the server refuses fails here instead of on an error page in the
// browser. Hydra answers an unknown client with a redirect whose query has
// error=invalid_client.
func checkAuthRequest(ctx context.Context, authURL, host, clientID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, authURL, nil)
	if err != nil {
		return err
	}

	client := &http.Client{
		Timeout:       30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to reach the sign-in page: %w", err)
	}

	_ = resp.Body.Close()

	location, err := resp.Location()
	if err != nil {
		return nil //nolint:nilerr // no redirect: the browser shows whatever the server serves
	}

	query := location.Query()

	switch query.Get("error") {
	case "":
		return nil
	case "invalid_client":
		return unknownClientError(host, clientID)
	default:
		return fmt.Errorf("%s refused the sign-in: %s: %s", host, query.Get("error"), query.Get("error_description"))
	}
}

// unknownClientError reports that host has no OAuth client clientID. With the
// oauth-login gate on, --oauth-client-id is the fix. With it off the flag is
// hidden and refused, and the sign-in can only be a stored session's own, so
// the message names the gate and the API-key way out instead.
func unknownClientError(host, clientID string) error {
	if features.Enabled(features.GateOAuthLogin) {
		return fmt.Errorf("%s has no OAuth client %q; pass --oauth-client-id with a client registered there", host, clientID)
	}

	return fmt.Errorf("%s has no OAuth client %q, the one of the stored OAuth session; "+
		"run 'dr auth logout' to drop it, or set %s=true and pass --oauth-client-id with a client registered there",
		host, clientID, features.EnvVarName(features.GateOAuthLogin))
}

// oauthLogin is one OAuth sign-in: authorization code with PKCE (RFC 7636) as
// a public client, redirected to a loopback address on any free port
// (RFC 8252). Hydra accepts any port on a registered loopback redirect URI.
type oauthLogin struct {
	flow     *BrowserFlow
	config   *oauth2.Config
	verifier string
}

// startOAuthLogin discovers host's endpoints and binds the callback listener.
// The caller must Close the returned flow.
func startOAuthLogin(ctx context.Context, host, clientID string) (*oauthLogin, error) {
	cfg, err := discoverOIDC(ctx, host)
	if err != nil {
		return nil, err
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("failed to bind the sign-in callback: %w", err)
	}

	login := &oauthLogin{
		config:   config.OAuthConfig(clientID, cfg.AuthorizationEndpoint, cfg.TokenEndpoint),
		verifier: oauth2.GenerateVerifier(),
	}
	login.config.RedirectURL = "http://" + listener.Addr().String() + "/callback"
	login.config.Scopes = []string{"openid", "offline_access"}

	state := oauth2.GenerateVerifier()
	authURL := login.config.AuthCodeURL(state, oauth2.S256ChallengeOption(login.verifier))

	if err := checkAuthRequest(ctx, authURL, host, clientID); err != nil {
		_ = listener.Close()

		return nil, err
	}

	login.flow = newFlow(listener, authURL, oauthCallback(state))

	return login, nil
}

// run sends the user to the browser, redeems the code and stores the session
// in viper. The caller persists it.
func (l *oauthLogin) run(ctx context.Context, opts LoginOptions) error {
	code, err := runLoginWithFlow(ctx, l.flow, opts)
	if err != nil {
		return err
	}

	tok, err := l.config.Exchange(config.OAuthContext(ctx), code, oauth2.VerifierOption(l.verifier))
	if err != nil {
		return fmt.Errorf("failed to redeem the sign-in code: %w", err)
	}

	config.SetOAuthSession(l.config.ClientID, l.config.Endpoint.TokenURL, tok)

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
