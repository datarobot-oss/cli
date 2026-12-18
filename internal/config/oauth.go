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
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/spf13/viper"
	"golang.org/x/oauth2"
	"gopkg.in/yaml.v3"
)

// Keys of an OAuth session, stored next to the endpoint. The access token
// itself is stored under DataRobotAPIKey, so every reader of the token works
// unchanged. A session exists when OAuthTokenEndpointKey is set: only a sign-in stores it.
const (
	OAuthClientIDKey      = "oauth-client-id"
	OAuthTokenEndpointKey = "oauth-token-endpoint"
	OAuthRefreshTokenKey  = "oauth-refresh-token"
	OAuthExpiryKey        = "oauth-expiry"
)

// OAuthModeKey is the viper key of `dr auth login --oauth`, which
// DATAROBOT_CLI_OAUTH also sets. It is never persisted.
const OAuthModeKey = "oauth"

// OAuthClientEnvKey holds DATAROBOT_CLI_OAUTH_CLIENT_ID. It is its own key, not
// OAuthClientIDKey, so the env var survives a cleared session. Never persisted.
const OAuthClientEnvKey = "oauth-client-id-env"

// DefaultOAuthClientID is the client dr signs in as when none is named.
const DefaultOAuthClientID = "dr-cli"

// OAuthKeys lists the session keys, for code that stores or clears them together.
var OAuthKeys = []string{OAuthClientIDKey, OAuthTokenEndpointKey, OAuthRefreshTokenKey, OAuthExpiryKey}

var oauthRefreshMu sync.Mutex

// oauthRefreshMargin is how long before expiry the access token is refreshed,
// so a command started now does not outlive its token.
const oauthRefreshMargin = 5 * time.Minute

// OAuthConfig is the public client clientID at tokenEndpoint. It sends
// client_id in the form, as a public client must.
func OAuthConfig(clientID, authEndpoint, tokenEndpoint string) *oauth2.Config {
	return &oauth2.Config{
		ClientID: clientID,
		Endpoint: oauth2.Endpoint{AuthURL: authEndpoint, TokenURL: tokenEndpoint, AuthStyle: oauth2.AuthStyleInParams},
	}
}

// OAuthContext bounds the token requests oauth2 makes with ctx.
func OAuthContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, oauth2.HTTPClient, &http.Client{Timeout: 30 * time.Second})
}

// IsOAuthSession reports whether the active credentials come from an OAuth sign-in.
func IsOAuthSession() bool {
	return viper.GetString(OAuthTokenEndpointKey) != ""
}

// SetOAuthSession stores a session in viper. The caller persists it.
func SetOAuthSession(clientID, tokenEndpoint string, tok *oauth2.Token) {
	viper.Set(DataRobotAPIKey, tok.AccessToken)
	viper.Set(OAuthClientIDKey, clientID)
	viper.Set(OAuthTokenEndpointKey, tokenEndpoint)
	viper.Set(OAuthRefreshTokenKey, tok.RefreshToken)
	viper.Set(OAuthExpiryKey, tok.Expiry.UTC().Format(time.RFC3339))
}

// ClearCredentials drops the access token or API key and any OAuth session
// from viper, keeping the endpoint. The caller persists the change.
func ClearCredentials() {
	viper.Set(DataRobotAPIKey, "")

	for _, key := range OAuthKeys {
		if viper.IsSet(key) {
			viper.Set(key, "")
		}
	}
}

// RequestedOAuthClientID returns the client a sign-in should use, or "" for an
// API key. With useOAuth (--oauth or DATAROBOT_CLI_OAUTH) it is
// DATAROBOT_CLI_OAUTH_CLIENT_ID, else the profile's client, else
// DefaultOAuthClientID. Without it, only a profile's OAuth session signs in
// with OAuth again.
func RequestedOAuthClientID(useOAuth bool) string {
	stored := ""
	if IsOAuthSession() {
		stored = viper.GetString(OAuthClientIDKey)
	}

	if !useOAuth {
		return stored
	}

	for _, clientID := range []string{viper.GetString(OAuthClientEnvKey), stored} {
		if clientID != "" {
			return clientID
		}
	}

	return DefaultOAuthClientID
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
// A refused refresh (400 or 401, RFC 6749 section 5.2) comes back as a 401
// HTTPStatusError, so callers treat it like a rejected API key and sign in
// again. Hydra replaces the refresh token on every use and refuses the old
// one, so the new one is written to disk before the access token is returned.
//
// Refreshes are serialized: oauthRefreshMu within this process, the lock
// file next to drconfig.yaml across dr processes. Whoever waited re-reads the
// saved session first, since the refresh token it holds may already be spent.
func oauthAccessToken(ctx context.Context) (string, error) {
	oauthRefreshMu.Lock()
	defer oauthRefreshMu.Unlock()

	if OAuthTokenFresh() {
		return viper.GetString(DataRobotAPIKey), nil
	}

	unlock, err := lockConfigFile()
	if err != nil {
		return "", err
	}

	defer unlock()

	if err := loadSavedOAuthSession(); err != nil {
		return "", err
	}

	if OAuthTokenFresh() {
		return viper.GetString(DataRobotAPIKey), nil
	}

	refreshToken := viper.GetString(OAuthRefreshTokenKey)
	if refreshToken == "" {
		return "", &HTTPStatusError{StatusCode: http.StatusUnauthorized}
	}

	clientID := viper.GetString(OAuthClientIDKey)
	tokenEndpoint := viper.GetString(OAuthTokenEndpointKey)

	tok, err := OAuthConfig(clientID, "", tokenEndpoint).
		TokenSource(OAuthContext(ctx), &oauth2.Token{RefreshToken: refreshToken}).Token()
	if err != nil {
		var retrieveErr *oauth2.RetrieveError
		if errors.As(err, &retrieveErr) {
			code := retrieveErr.Response.StatusCode
			if code == http.StatusBadRequest {
				code = http.StatusUnauthorized
			}

			return "", &HTTPStatusError{StatusCode: code}
		}

		return "", err
	}

	SetOAuthSession(clientID, tokenEndpoint, tok)

	if err := updateConfigFile(oauthSessionPath, append([]string{DataRobotAPIKey}, OAuthKeys...)); err != nil {
		return "", errors.Join(errors.New("failed to save the refreshed token"), err)
	}

	return tok.AccessToken, nil
}

// lockConfigFile takes an exclusive lock on drconfig.yaml.lock, waiting for
// another dr process to release it, and returns the function that releases it.
// The lock is advisory: it guards dr processes on one machine, not other tools.
func lockConfigFile() (func(), error) {
	if err := CreateConfigFileDirIfNotExists(); err != nil {
		return nil, err
	}

	configFile, err := resolveConfigFilePath()
	if err != nil {
		return nil, err
	}

	f, err := os.OpenFile(configFile+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open config lock: %w", err)
	}

	if err := lockFileExclusive(f); err != nil {
		_ = f.Close()

		return nil, fmt.Errorf("lock config: %w", err)
	}

	return func() {
		_ = unlockFile(f)
		_ = f.Close()
	}, nil
}

// loadSavedOAuthSession replaces the active profile's session in memory with
// the one saved in drconfig.yaml.
func loadSavedOAuthSession() error {
	configFile, err := resolveConfigFilePath()
	if err != nil {
		return err
	}

	node, err := readYAMLNode(configFile)
	if err != nil {
		return err
	}

	for _, key := range append([]string{DataRobotAPIKey}, OAuthKeys...) {
		if value := nodeStringAt(node, oauthSessionPath(node, key)); value != "" {
			viper.Set(key, value)
		}
	}

	return nil
}

// oauthSessionPath returns the YAML path of a session key: in the active
// profile when it has its own endpoint or token, else at the root, whose
// session such a profile uses (see applyProfile). A refresh must go back where
// the session came from, or the profile gets a token without an endpoint.
func oauthSessionPath(node *yaml.Node, key string) string {
	section := mappingValueNode(profilesMappingNode(node), profileSectionName(node, ActiveProfile()))
	if mappingValueNode(section, DataRobotURL) == nil && mappingValueNode(section, DataRobotAPIKey) == nil {
		return key
	}

	return profileDestPath(node, key)
}

// nodeStringAt returns the scalar at a dotted path in a YAML mapping, or "".
func nodeStringAt(node *yaml.Node, path string) string {
	for _, part := range strings.Split(path, ".") {
		node = mappingValueNode(node, part)
	}

	if node == nil || node.Kind != yaml.ScalarNode {
		return ""
	}

	return node.Value
}
