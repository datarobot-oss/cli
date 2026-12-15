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
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/datarobot/cli/internal/testutil"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setOAuthSession stores a session whose access token expires at expiry.
func setOAuthSession(tokenEndpoint string, expiry time.Time) {
	viper.Set(DataRobotURL, "https://grid.example.com/api/v2")
	viper.Set(DataRobotAPIKey, "access-1")
	viper.Set(OAuthClientIDKey, "acme-cli")
	viper.Set(OAuthTokenEndpointKey, tokenEndpoint)
	viper.Set(OAuthRefreshTokenKey, "refresh-1")
	viper.Set(OAuthExpiryKey, expiry.UTC().Format(time.RFC3339))
}

func TestGetAPIKey_OAuthFreshTokenSendsNoRequest(t *testing.T) {
	setupWriteTest(t)

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a fresh token must not be refreshed or verified")
	}))
	defer server.Close()

	setOAuthSession(server.URL, time.Now().Add(time.Hour))

	token, err := GetAPIKey(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "access-1", token)
}

func TestGetAPIKey_OAuthRefreshesAndPersists(t *testing.T) {
	configFile := setupWriteTest(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NoError(t, r.ParseForm())
		assert.Equal(t, "refresh_token", r.PostForm.Get("grant_type"))
		assert.Equal(t, "refresh-1", r.PostForm.Get("refresh_token"))
		assert.Equal(t, "acme-cli", r.PostForm.Get("client_id"))

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"access-2","refresh_token":"refresh-2","expires_in":3600}`))
	}))
	defer server.Close()

	// Inside the refresh margin, not yet expired.
	setOAuthSession(server.URL, time.Now().Add(time.Minute))

	token, err := GetAPIKey(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "access-2", token)
	assert.True(t, OAuthTokenFresh())

	stored := readRawYAML(t, configFile)
	assert.Equal(t, "access-2", stored[DataRobotAPIKey])
	assert.Equal(t, "refresh-2", stored[OAuthRefreshTokenKey], "Hydra refuses a used refresh token, so the new one must be on disk")
}

func TestGetAPIKey_OAuthRefusedRefreshIsUnauthorized(t *testing.T) {
	setupWriteTest(t)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
	}))
	defer server.Close()

	setOAuthSession(server.URL, time.Now().Add(-time.Minute))

	_, err := GetAPIKey(context.Background())

	var statusErr *HTTPStatusError

	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, http.StatusUnauthorized, statusErr.StatusCode, "a refused grant must start a new sign-in")
}

func TestGetAPIKey_OAuthExpiredWithoutRefreshToken(t *testing.T) {
	setupWriteTest(t)
	setOAuthSession("http://127.0.0.1:1", time.Now().Add(-time.Minute))
	viper.Set(OAuthRefreshTokenKey, "")

	_, err := GetAPIKey(context.Background())

	var statusErr *HTTPStatusError

	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, http.StatusUnauthorized, statusErr.StatusCode)
}

func TestSetURLToConfig_NewEndpointDropsOAuthSession(t *testing.T) {
	setupWriteTest(t)
	setOAuthSession("https://grid.example.com/oauth2/token", time.Now().Add(time.Hour))

	require.NoError(t, SetURLToConfig("https://grid.example.com"))
	assert.True(t, IsOAuthSession(), "the same endpoint keeps the session")

	require.NoError(t, SetURLToConfig("https://other.example.com"))
	assert.False(t, IsOAuthSession())
	assert.Empty(t, viper.GetString(OAuthRefreshTokenKey))
	assert.Empty(t, viper.GetString(DataRobotAPIKey), "the access token must not be reused as an API key on another endpoint")
}

func TestApplyProfile_DoesNotInheritRootOAuthSession(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)

	tempDir := t.TempDir()
	testutil.SetTestHomeDir(t, tempDir)

	configFile := filepath.Join(tempDir, "drconfig.yaml")
	rawYAML := `endpoint: https://grid.example.com/api/v2
token: root-access
oauth-client-id: acme-cli
oauth-refresh-token: root-refresh
profiles:
  saas:
    endpoint: https://app.datarobot.com/api/v2
    token: saas-key
`
	require.NoError(t, os.WriteFile(configFile, []byte(rawYAML), 0o600))

	viper.SetConfigFile(configFile)
	require.NoError(t, viper.ReadInConfig())

	require.NoError(t, applyProfile("saas"))

	assert.False(t, IsOAuthSession(), "an API-key profile must not refresh with the root profile's OAuth session")
	assert.Empty(t, viper.GetString(OAuthRefreshTokenKey))
}
