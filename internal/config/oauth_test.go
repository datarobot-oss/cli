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

func TestGetAPIKey_OAuthNeedsNewSignIn(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
	}))
	defer server.Close()

	for name, refreshToken := range map[string]string{"refused refresh": "refresh-1", "no refresh token": ""} {
		t.Run(name, func(t *testing.T) {
			setupWriteTest(t)
			setOAuthSession(server.URL, time.Now().Add(-time.Minute))
			viper.Set(OAuthRefreshTokenKey, refreshToken)

			_, err := GetAPIKey(context.Background())

			var statusErr *HTTPStatusError

			require.ErrorAs(t, err, &statusErr)
			assert.Equal(t, http.StatusUnauthorized, statusErr.StatusCode, "a 401 starts a new sign-in")
		})
	}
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

func TestDebugViperConfig_RedactsRefreshToken(t *testing.T) {
	setupWriteTest(t)
	setOAuthSession("https://grid.example.com/oauth2/token", time.Now().Add(time.Hour))
	viper.Set("profiles.grid."+OAuthRefreshTokenKey, "refresh-profile")

	out, err := DebugViperConfig()

	require.NoError(t, err)
	assert.NotContains(t, out, "refresh-1")
	assert.NotContains(t, out, "refresh-profile")
}

// Another dr process refreshed while this one waited for the lock: the saved
// tokens win, and the spent refresh token is never sent.
func TestGetAPIKey_OAuthTakesTokenSavedByAnotherProcess(t *testing.T) {
	configFile := setupWriteTest(t)

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the saved token is fresh; nothing to refresh")
	}))
	defer server.Close()

	setOAuthSession(server.URL, time.Now().Add(time.Minute))
	require.NoError(t, UpdateConfigFile(append([]string{DataRobotURL, DataRobotAPIKey}, OAuthKeys...)...))

	viper.Set(DataRobotAPIKey, "access-2")
	viper.Set(OAuthRefreshTokenKey, "refresh-2")
	viper.Set(OAuthExpiryKey, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	require.NoError(t, UpdateConfigFile(append([]string{DataRobotAPIKey}, OAuthKeys...)...))

	setOAuthSession(server.URL, time.Now().Add(time.Minute))

	token, err := GetAPIKey(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "access-2", token)
	assert.Equal(t, "refresh-2", viper.GetString(OAuthRefreshTokenKey))
	assert.FileExists(t, configFile+".lock")
}

func TestRequestedOAuthClientID(t *testing.T) {
	setupWriteTest(t)

	assert.Empty(t, RequestedOAuthClientID(false))

	setOAuthSession("https://grid.example.com/oauth2/token", time.Now().Add(time.Hour))
	assert.Equal(t, "acme-cli", RequestedOAuthClientID(false), "a stored session signs in again with its client")

	ClearCredentials()
	viper.Set(OAuthClientIDKey, "leftover-cli")
	assert.Empty(t, RequestedOAuthClientID(false), "a client ID without a session is not one")

	assert.Equal(t, DefaultOAuthClientID, RequestedOAuthClientID(true))

	viper.Set(OAuthClientEnvKey, "env-cli")
	assert.Equal(t, "env-cli", RequestedOAuthClientID(true))
}

func TestUpdateConfigFile_APIKeyProfileGetsNoEmptyOAuthKeys(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)

	tempDir := t.TempDir()
	testutil.SetTestHomeDir(t, tempDir)

	configFile := filepath.Join(tempDir, "drconfig.yaml")
	rawYAML := `endpoint: https://grid.example.com/api/v2
token: root-access
oauth-token-endpoint: https://grid.example.com/oauth2/token
oauth-refresh-token: root-refresh
profiles:
  saas:
    endpoint: https://app.datarobot.com/api/v2
    token: old-key
`
	require.NoError(t, os.WriteFile(configFile, []byte(rawYAML), 0o600))

	viper.SetConfigFile(configFile)
	require.NoError(t, viper.ReadInConfig())
	viper.Set("profile", "saas")
	require.NoError(t, applyProfile("saas"))

	// What an API-key sign-in does.
	ClearCredentials()
	viper.Set(DataRobotAPIKey, "new-key")
	require.NoError(t, UpdateConfigFile(append([]string{DataRobotURL, DataRobotAPIKey}, OAuthKeys...)...))

	stored := readRawYAML(t, configFile)
	saas := stored["profiles"].(map[string]any)["saas"].(map[string]any)

	assert.Equal(t, map[string]any{"endpoint": "https://app.datarobot.com/api/v2", "token": "new-key"}, saas)
	assert.Equal(t, "root-refresh", stored[OAuthRefreshTokenKey], "the root session is untouched")
}

func TestUpdateConfigFile_LogoutRemovesOAuthKeys(t *testing.T) {
	configFile := setupWriteTest(t)

	setOAuthSession("https://grid.example.com/oauth2/token", time.Now().Add(time.Hour))
	require.NoError(t, UpdateConfigFile(append([]string{DataRobotURL, DataRobotAPIKey}, OAuthKeys...)...))

	ClearCredentials()
	require.NoError(t, UpdateConfigFile(append([]string{DataRobotAPIKey}, OAuthKeys...)...))

	stored := readRawYAML(t, configFile)
	for _, key := range OAuthKeys {
		assert.NotContains(t, stored, key)
	}
}

func TestGetAPIKey_ProfileRefreshesRootSessionInPlace(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"access-2","refresh_token":"refresh-2","expires_in":3600}`))
	}))
	defer server.Close()

	tempDir := t.TempDir()
	testutil.SetTestHomeDir(t, tempDir)

	configFile := filepath.Join(tempDir, "drconfig.yaml")
	rawYAML := "endpoint: https://grid.example.com/api/v2\ntoken: access-1\noauth-client-id: acme-cli\n" +
		"oauth-token-endpoint: " + server.URL + "\noauth-refresh-token: refresh-1\n" +
		"oauth-expiry: " + time.Now().Add(-time.Minute).UTC().Format(time.RFC3339) + "\n" +
		"profiles:\n  p:\n    ca-cert: /x.pem\n"
	require.NoError(t, os.WriteFile(configFile, []byte(rawYAML), 0o600))

	viper.SetConfigFile(configFile)
	require.NoError(t, viper.ReadInConfig())
	viper.Set(ProfileKey, "p")
	require.NoError(t, applyProfile("p"))

	token, err := GetAPIKey(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "access-2", token)

	stored := readRawYAML(t, configFile)
	assert.Equal(t, "refresh-2", stored[OAuthRefreshTokenKey], "the root holds the session the profile uses")
	assert.Equal(t, map[string]any{"ca-cert": "/x.pem"}, stored["profiles"].(map[string]any)["p"])
}

func TestCreateConfigFileDirIfNotExists_UsesConfigInUse(t *testing.T) {
	viper.Reset()
	t.Cleanup(viper.Reset)

	homeDir := t.TempDir()
	testutil.SetTestHomeDir(t, homeDir)

	custom := filepath.Join(t.TempDir(), "sub", "custom.yaml")
	viper.SetConfigFile(custom)

	require.NoError(t, CreateConfigFileDirIfNotExists())

	assert.FileExists(t, custom)

	defaultPath, err := defaultConfigFilePath()
	require.NoError(t, err)
	assert.NoFileExists(t, defaultPath)
}
