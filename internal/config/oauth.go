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

package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Keys of an OAuth session, stored next to the endpoint. The access token
// itself is stored under DataRobotAPIKey, so every reader of the token works
// unchanged. A session exists when OAuthClientIDKey is set.
const (
	OAuthClientIDKey      = "oauth-client-id"
	OAuthTokenEndpointKey = "oauth-token-endpoint"
	OAuthRefreshTokenKey  = "oauth-refresh-token"
	OAuthExpiryKey        = "oauth-expiry"
)

// OAuthKeys lists the session keys, for code that stores or clears them together.
var OAuthKeys = []string{OAuthClientIDKey, OAuthTokenEndpointKey, OAuthRefreshTokenKey, OAuthExpiryKey}

// oauthRefreshMargin is how long before expiry the access token is refreshed,
// so a command started now does not outlive its token.
const oauthRefreshMargin = 5 * time.Minute

// OAuthToken is a token endpoint's answer (RFC 6749 section 5.1).
type OAuthToken struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

// IsOAuthSession reports whether the active credentials come from an OAuth sign-in.
func IsOAuthSession() bool {
	return viper.GetString(OAuthClientIDKey) != ""
}

// SetOAuthSession stores a session in viper. The caller persists it.
func SetOAuthSession(clientID, tokenEndpoint string, tok OAuthToken) {
	viper.Set(DataRobotAPIKey, tok.AccessToken)
	viper.Set(OAuthClientIDKey, clientID)
	viper.Set(OAuthTokenEndpointKey, tokenEndpoint)
	viper.Set(OAuthRefreshTokenKey, tok.RefreshToken)
	viper.Set(OAuthExpiryKey, time.Now().Add(time.Duration(tok.ExpiresIn)*time.Second).UTC().Format(time.RFC3339))
}

// ClearOAuthSession drops the session from viper, if there is one. The caller persists it.
func ClearOAuthSession() {
	for _, key := range OAuthKeys {
		if viper.IsSet(key) {
			viper.Set(key, "")
		}
	}
}

// RequestOAuthToken posts form to a token endpoint. A refused grant (400 or
// 401, RFC 6749 section 5.2) comes back as a 401 HTTPStatusError, so callers
// treat it like a rejected API key and sign in again.
func RequestOAuthToken(ctx context.Context, tokenEndpoint string, form url.Values) (OAuthToken, error) {
	var tok OAuthToken

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return tok, err
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", getUserAgent(ctx))

	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return tok, err
	}

	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized:
		return tok, &HTTPStatusError{StatusCode: http.StatusUnauthorized}
	case resp.StatusCode != http.StatusOK:
		return tok, &HTTPStatusError{StatusCode: resp.StatusCode}
	}

	if err := json.NewDecoder(resp.Body).Decode(&tok); err != nil {
		return tok, fmt.Errorf("invalid token response from %s: %w", tokenEndpoint, err)
	}

	if tok.AccessToken == "" {
		return tok, fmt.Errorf("token response from %s has no access_token", tokenEndpoint)
	}

	return tok, nil
}

// OAuthTokenFresh reports whether the stored access token is valid for at
// least oauthRefreshMargin more.
func OAuthTokenFresh() bool {
	expiry, err := time.Parse(time.RFC3339, viper.GetString(OAuthExpiryKey))

	return err == nil && viper.GetString(DataRobotAPIKey) != "" && time.Until(expiry) > oauthRefreshMargin
}

// oauthAccessToken returns the stored access token, first refreshing it when
// it is about to expire. It never probes /version/: the Agent Runtime Grid has
// no such route, and the expiry already says how long the token works.
//
// Hydra replaces the refresh token on every use and refuses the old one, so the
// new one is written to disk before the access token is returned.
func oauthAccessToken(ctx context.Context) (string, error) {
	if OAuthTokenFresh() {
		return viper.GetString(DataRobotAPIKey), nil
	}

	refreshToken := viper.GetString(OAuthRefreshTokenKey)
	if refreshToken == "" {
		return "", &HTTPStatusError{StatusCode: http.StatusUnauthorized}
	}

	clientID := viper.GetString(OAuthClientIDKey)
	tokenEndpoint := viper.GetString(OAuthTokenEndpointKey)

	// ponytail: two dr processes refreshing at once both send the same refresh
	// token; the loser gets invalid_grant and signs in again. Add a file lock
	// around the refresh if that shows up in practice.
	tok, err := RequestOAuthToken(ctx, tokenEndpoint, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
		"client_id":     {clientID},
	})
	if err != nil {
		return "", err
	}

	if tok.RefreshToken == "" {
		tok.RefreshToken = refreshToken
	}

	SetOAuthSession(clientID, tokenEndpoint, tok)

	if err := UpdateConfigFile(append([]string{DataRobotAPIKey}, OAuthKeys...)...); err != nil {
		return "", errors.Join(errors.New("failed to save the refreshed token"), err)
	}

	return tok.AccessToken, nil
}
