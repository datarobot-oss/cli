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

package telemetry

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/drapi"
	"github.com/datarobot/cli/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func sha256Fingerprint(token string) string {
	hash := sha256.Sum256([]byte(token))

	return hex.EncodeToString(hash[:])
}

func TestRetrieveAccountInfo_FreshAPI(t *testing.T) {
	tmpDir := t.TempDir()

	testutil.SetXDGEnv(t, "XDG_CONFIG_HOME", tmpDir)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v2/account/info/", r.URL.Path)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"uid":"fresh-uid","email":"parakeet@datarobot.com","orgId":"parakeet","tenantId":"parakeet-jones"}`))
	}))
	defer server.Close()

	defer viperx.Reset()
	defer resetTokenForTest(t, "test-token")()

	viperx.Set(config.DataRobotURL, server.URL+"/api/v2")
	viperx.Set(config.DataRobotAPIKey, "test-token")

	result, err := retrieveAccountInfo()

	require.NoError(t, err)
	assert.Equal(t, "fresh-uid", result.UID)
	assert.Equal(t, "parakeet", result.OrganizationID)
	assert.Equal(t, "parakeet-jones", result.TenantID)

	cachePath := filepath.Join(tmpDir, "datarobot", userIDFileName)
	data, err := os.ReadFile(cachePath)

	require.NoError(t, err)

	var cached accountCache

	err = json.Unmarshal(data, &cached)

	require.NoError(t, err)
	assert.Equal(t, "fresh-uid", cached.UID)
	assert.Equal(t, "parakeet", cached.OrganizationID)
	assert.Equal(t, "parakeet-jones", cached.TenantID)

	assert.Equal(t, server.URL, cached.Endpoint)
	assert.Equal(t, sha256Fingerprint("test-token"), cached.TokenFingerprint)
}

func TestRetrieveAccountInfo_FilePermissions(t *testing.T) {
	tmpDir := t.TempDir()

	testutil.SetXDGEnv(t, "XDG_CONFIG_HOME", tmpDir)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"uid":"test-uid","email":"parakeet@datarobot.com","orgId":"parakeet","tenantId":"parakeet-jones"}`))
	}))
	defer server.Close()

	defer viperx.Reset()
	defer resetTokenForTest(t, "test-token")()

	viperx.Set(config.DataRobotURL, server.URL+"/api/v2")
	viperx.Set(config.DataRobotAPIKey, "test-token")

	_, _ = retrieveAccountInfo()

	cachePath := filepath.Join(tmpDir, "datarobot", userIDFileName)
	info, err := os.Stat(cachePath)

	require.NoError(t, err)

	if runtime.GOOS == "windows" {
		return // Unix permission bits are not enforced on Windows.
	}

	assert.Equal(t, os.FileMode(0o600), info.Mode()&os.ModePerm)
}

func TestRetrieveAccountInfo_CacheHit(t *testing.T) {
	tmpDir := t.TempDir()

	testutil.SetXDGEnv(t, "XDG_CONFIG_HOME", tmpDir)

	defer viperx.Reset()
	defer resetTokenForTest(t, "test-token")()

	viperx.Set(config.DataRobotURL, "https://test.example.com/api/v2")
	viperx.Set(config.DataRobotAPIKey, "test-token")

	configDir := filepath.Join(tmpDir, "datarobot")

	err := os.MkdirAll(configDir, 0o700)

	require.NoError(t, err)

	cached := accountCache{
		UID:              "cached-uid-123",
		Endpoint:         "https://test.example.com",
		TokenFingerprint: sha256Fingerprint("test-token"),
		OrganizationID:   "parakeet",
		TenantID:         "parakeet-jones",
	}
	data, err := json.Marshal(cached)

	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(configDir, userIDFileName), data, 0o600)

	require.NoError(t, err)

	result, err := retrieveAccountInfo()

	require.NoError(t, err)
	assert.Equal(t, "cached-uid-123", result.UID)
	assert.Equal(t, "parakeet", result.OrganizationID)
	assert.Equal(t, "parakeet-jones", result.TenantID)
}

func TestRetrieveAccountInfo_CacheMiss_EndpointChanged(t *testing.T) {
	tmpDir := t.TempDir()

	testutil.SetXDGEnv(t, "XDG_CONFIG_HOME", tmpDir)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"uid":"new-uid-456","email":"parakeet@datarobot.com","orgId":"parakeet","tenantId":"parakeet-jones"}`))
	}))
	defer server.Close()

	defer viperx.Reset()
	defer resetTokenForTest(t, "test-token")()

	viperx.Set(config.DataRobotURL, server.URL+"/api/v2")

	configDir := filepath.Join(tmpDir, "datarobot")

	err := os.MkdirAll(configDir, 0o700)

	require.NoError(t, err)

	cached := accountCache{
		UID:              "cached-uid-123",
		Endpoint:         "https://old.example.com",
		TokenFingerprint: sha256Fingerprint("test-token"),
		OrganizationID:   "parakeet",
		TenantID:         "parakeet-jones",
	}
	data, err := json.Marshal(cached)

	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(configDir, userIDFileName), data, 0o600)

	require.NoError(t, err)

	result, err := retrieveAccountInfo()

	require.NoError(t, err)
	assert.Equal(t, "new-uid-456", result.UID)
	assert.Equal(t, "parakeet", result.OrganizationID)
	assert.Equal(t, "parakeet-jones", result.TenantID)
}

func TestRetrieveAccountInfo_CacheMiss_TokenChanged(t *testing.T) {
	tmpDir := t.TempDir()

	testutil.SetXDGEnv(t, "XDG_CONFIG_HOME", tmpDir)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"uid":"new-uid-789","email":"parakeet@datarobot.com","orgId":"parakeet","tenantId":"parakeet-jones"}`))
	}))
	defer server.Close()

	defer viperx.Reset()
	defer resetTokenForTest(t, "new-token")()

	viperx.Set(config.DataRobotURL, server.URL+"/api/v2")

	configDir := filepath.Join(tmpDir, "datarobot")

	err := os.MkdirAll(configDir, 0o700)

	require.NoError(t, err)

	cached := accountCache{
		UID:              "cached-uid-123",
		Endpoint:         server.URL,
		TokenFingerprint: sha256Fingerprint("old-token"),
		OrganizationID:   "parakeet",
		TenantID:         "parakeet-jones",
	}
	data, err := json.Marshal(cached)

	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(configDir, userIDFileName), data, 0o600)

	require.NoError(t, err)

	result, err := retrieveAccountInfo()

	require.NoError(t, err)
	assert.Equal(t, "new-uid-789", result.UID)
	assert.Equal(t, "parakeet", result.OrganizationID)
	assert.Equal(t, "parakeet-jones", result.TenantID)
}

func TestRetrieveAccountInfo_CacheMiss_NoFile(t *testing.T) {
	tmpDir := t.TempDir()

	testutil.SetXDGEnv(t, "XDG_CONFIG_HOME", tmpDir)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"uid":"api-uid-000","email":"parakeet@datarobot.com","orgId":"parakeet","tenantId":"parakeet-jones"}`))
	}))
	defer server.Close()

	defer viperx.Reset()
	defer resetTokenForTest(t, "test-token")()

	viperx.Set(config.DataRobotURL, server.URL+"/api/v2")

	result, err := retrieveAccountInfo()

	require.NoError(t, err)
	assert.Equal(t, "api-uid-000", result.UID)
	assert.Equal(t, "parakeet", result.OrganizationID)
	assert.Equal(t, "parakeet-jones", result.TenantID)
}

func TestRetrieveAccountInfo_CacheMiss_CorruptJSON(t *testing.T) {
	tmpDir := t.TempDir()

	testutil.SetXDGEnv(t, "XDG_CONFIG_HOME", tmpDir)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"uid":"recovery-uid","email":"parakeet@datarobot.com","orgId":"parakeet","tenantId":"parakeet-jones"}`))
	}))
	defer server.Close()

	defer viperx.Reset()
	defer resetTokenForTest(t, "test-token")()

	viperx.Set(config.DataRobotURL, server.URL+"/api/v2")

	configDir := filepath.Join(tmpDir, "datarobot")

	err := os.MkdirAll(configDir, 0o700)

	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(configDir, userIDFileName), []byte("not json"), 0o600)

	require.NoError(t, err)

	result, err := retrieveAccountInfo()

	require.NoError(t, err)
	assert.Equal(t, "recovery-uid", result.UID)
	assert.Equal(t, "parakeet", result.OrganizationID)
	assert.Equal(t, "parakeet-jones", result.TenantID)
}

func TestRetrieveAccountInfo_TokenChange_UpdatesCache(t *testing.T) {
	tmpDir := t.TempDir()

	testutil.SetXDGEnv(t, "XDG_CONFIG_HOME", tmpDir)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"uid":"new-token-uid","email":"parakeet@datarobot.com","orgId":"parakeet","tenantId":"parakeet-jones"}`))
	}))
	defer server.Close()

	defer viperx.Reset()
	defer resetTokenForTest(t, "new-token")()

	viperx.Set(config.DataRobotURL, server.URL+"/api/v2")
	viperx.Set(config.DataRobotAPIKey, "new-token")

	configDir := filepath.Join(tmpDir, "datarobot")

	err := os.MkdirAll(configDir, 0o700)

	require.NoError(t, err)

	stale := accountCache{
		UID:              "stale-uid",
		Endpoint:         server.URL,
		TokenFingerprint: sha256Fingerprint("old-token"),
		OrganizationID:   "old-parakeet",
		TenantID:         "old-parakeet-jones",
	}
	data, err := json.Marshal(stale)

	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(configDir, userIDFileName), data, 0o600)

	require.NoError(t, err)

	result, err := retrieveAccountInfo()

	require.NoError(t, err)
	assert.Equal(t, "new-token-uid", result.UID)
	assert.Equal(t, "parakeet", result.OrganizationID)
	assert.Equal(t, "parakeet-jones", result.TenantID)

	updatedData, err := os.ReadFile(filepath.Join(configDir, userIDFileName))

	require.NoError(t, err)

	var updated accountCache

	err = json.Unmarshal(updatedData, &updated)

	require.NoError(t, err)
	assert.Equal(t, "new-token-uid", updated.UID)
	assert.Equal(t, "parakeet", updated.OrganizationID)
	assert.Equal(t, "parakeet-jones", updated.TenantID)
	assert.Equal(t, server.URL, updated.Endpoint)
	assert.Equal(t, sha256Fingerprint("new-token"), updated.TokenFingerprint)
}

func TestRetrieveAccountInfo_APIFailureReturnsError(t *testing.T) {
	tmpDir := t.TempDir()

	testutil.SetXDGEnv(t, "XDG_CONFIG_HOME", tmpDir)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	server.Close()

	defer viperx.Reset()
	defer resetTokenForTest(t, "test-token")()

	viperx.Set(config.DataRobotURL, server.URL+"/api/v2")

	result, err := retrieveAccountInfo()

	require.Error(t, err)
	assert.Empty(t, result.UID)
	assert.Empty(t, result.OrganizationID)
	assert.Empty(t, result.TenantID)
}

func TestGetAccountInfo_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v2/account/info/", r.URL.Path)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"uid":"account-uid-123","email":"parakeet@datarobot.com","orgId":"parakeet","tenantId":"parakeet-jones"}`))
	}))
	defer server.Close()

	defer resetTokenForTest(t, "test-token")()
	defer viperx.Reset()

	viperx.Set(config.DataRobotURL, server.URL+"/api/v2")

	info, err := GetAccountInfo()
	require.NoError(t, err)
	assert.Equal(t, "account-uid-123", info.UID)
	assert.Equal(t, "parakeet", info.OrgID)
	require.NotNil(t, info.TenantID)
	assert.Equal(t, "parakeet-jones", *info.TenantID)
}

func TestGetAccountInfo_Unauthorized(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	defer resetTokenForTest(t, "test-token")()
	defer viperx.Reset()

	viperx.Set(config.DataRobotURL, server.URL+"/api/v2")

	info, err := GetAccountInfo()
	require.Error(t, err)
	assert.Nil(t, info)
}

func TestRetrieveAccountInfo_PartialCache_RefetchesAndUpgrades(t *testing.T) {
	tmpDir := t.TempDir()

	testutil.SetXDGEnv(t, "XDG_CONFIG_HOME", tmpDir)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v2/account/info/", r.URL.Path)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"uid":"cached-uid-123","email":"parakeet@datarobot.com","orgId":"parakeet","tenantId":"parakeet-jones"}`))
	}))
	defer server.Close()

	defer viperx.Reset()
	defer resetTokenForTest(t, "test-token")()

	viperx.Set(config.DataRobotURL, server.URL+"/api/v2")
	viperx.Set(config.DataRobotAPIKey, "test-token")

	configDir := filepath.Join(tmpDir, "datarobot")

	err := os.MkdirAll(configDir, 0o700)

	require.NoError(t, err)

	// Simulate an old cache file that only had UID (no org/tenant)
	partial := accountCache{
		UID:              "cached-uid-123",
		Endpoint:         server.URL,
		TokenFingerprint: sha256Fingerprint("test-token"),
		// OrganizationID and TenantID are intentionally empty
	}
	data, err := json.Marshal(partial)

	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(configDir, userIDFileName), data, 0o600)

	require.NoError(t, err)

	result, err := retrieveAccountInfo()

	require.NoError(t, err)
	assert.Equal(t, "cached-uid-123", result.UID)
	assert.Equal(t, "parakeet", result.OrganizationID)
	assert.Equal(t, "parakeet-jones", result.TenantID)

	// Verify the cache was upgraded in place
	updatedData, err := os.ReadFile(filepath.Join(configDir, userIDFileName))

	require.NoError(t, err)

	var updated accountCache

	err = json.Unmarshal(updatedData, &updated)

	require.NoError(t, err)
	assert.Equal(t, "cached-uid-123", updated.UID)
	assert.Equal(t, "parakeet", updated.OrganizationID)
	assert.Equal(t, "parakeet-jones", updated.TenantID)
}

// This test verifies that if the account info API call fails, but we have a partial
// account info cache, we still return the cached info rather than erroring out.
// This is possible for users who have used CLI v0.2.64 or v0.2.65, and have then
// upgraded to v0.2.66+ which introduced the new cache format with org/tenant fields.
func TestRetrieveAccountInfo_PartialCache_NetworkErrorReturnsUID(t *testing.T) {
	tmpDir := t.TempDir()

	testutil.SetXDGEnv(t, "XDG_CONFIG_HOME", tmpDir)

	// Create and immediately close server to force a network error.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	serverURL := server.URL

	server.Close()

	defer viperx.Reset()
	defer resetTokenForTest(t, "test-token")()

	viperx.Set(config.DataRobotURL, serverURL+"/api/v2")
	viperx.Set(config.DataRobotAPIKey, "test-token")

	configDir := filepath.Join(tmpDir, "datarobot")

	err := os.MkdirAll(configDir, 0o700)

	require.NoError(t, err)

	// Simulate an old cache file that only had UID (no org/tenant).
	partial := accountCache{
		UID:              "cached-uid-123",
		Endpoint:         serverURL,
		TokenFingerprint: sha256Fingerprint("test-token"),
		// OrganizationID and TenantID are intentionally empty (old cache format).
	}
	data, err := json.Marshal(partial)

	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(configDir, userIDFileName), data, 0o600)

	require.NoError(t, err)

	// Call should succeed and return the cached UID even though the API call fails.
	result, err := retrieveAccountInfo()

	require.NoError(t, err)
	assert.Equal(t, "cached-uid-123", result.UID)
	// org/tenant will be empty since we couldn't fetch them.
	assert.Empty(t, result.OrganizationID)
	assert.Empty(t, result.TenantID)
}

// This test verifies that if the account info API call fails, but we have a complete
// account info cache (including org/tenant), we still return the cached info rather
// than erroring out. This is possible for users using the CLI v0.2.66 or later.
func TestRetrieveAccountInfo_CompleteCache_NetworkErrorReturnsAllCachedFields(t *testing.T) {
	tmpDir := t.TempDir()

	testutil.SetXDGEnv(t, "XDG_CONFIG_HOME", tmpDir)

	// Create and immediately close server to force a network error.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	serverURL := server.URL

	server.Close()

	defer viperx.Reset()
	defer resetTokenForTest(t, "test-token")()

	viperx.Set(config.DataRobotURL, serverURL+"/api/v2")
	viperx.Set(config.DataRobotAPIKey, "test-token")

	configDir := filepath.Join(tmpDir, "datarobot")

	err := os.MkdirAll(configDir, 0o700)

	require.NoError(t, err)

	// Complete cache with all fields populated.
	complete := accountCache{
		UID:              "cached-uid-456",
		Endpoint:         serverURL,
		TokenFingerprint: sha256Fingerprint("test-token"),
		OrganizationID:   "parakeet",
		TenantID:         "parakeet-jones",
	}
	data, err := json.Marshal(complete)

	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(configDir, userIDFileName), data, 0o600)

	require.NoError(t, err)

	// Call should succeed and return all cached fields despite API call failure.
	result, err := retrieveAccountInfo()

	require.NoError(t, err)
	assert.Equal(t, "cached-uid-456", result.UID)
	assert.Equal(t, "parakeet", result.OrganizationID)
	assert.Equal(t, "parakeet-jones", result.TenantID)
}

func TestRetrieveAccountInfo_StaleCache_NetworkErrorReturnsError(t *testing.T) {
	tmpDir := t.TempDir()

	testutil.SetXDGEnv(t, "XDG_CONFIG_HOME", tmpDir)

	// Create and immediately close server to force a network error.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	serverURL := server.URL

	server.Close()

	defer viperx.Reset()
	defer resetTokenForTest(t, "test-token")()

	viperx.Set(config.DataRobotURL, serverURL+"/api/v2")
	viperx.Set(config.DataRobotAPIKey, "test-token")

	configDir := filepath.Join(tmpDir, "datarobot")

	err := os.MkdirAll(configDir, 0o700)

	require.NoError(t, err)

	// Stale cache: endpoint does not match the current config.
	stale := accountCache{
		UID:              "stale-uid-456",
		Endpoint:         "https://old.example.com",
		TokenFingerprint: sha256Fingerprint("test-token"),
		OrganizationID:   "parakeet",
		TenantID:         "parakeet-jones",
	}
	data, err := json.Marshal(stale)

	require.NoError(t, err)

	err = os.WriteFile(filepath.Join(configDir, userIDFileName), data, 0o600)

	require.NoError(t, err)

	// Call should fail because the stale cache does not match endpoint/token.
	result, err := retrieveAccountInfo()

	require.Error(t, err)
	assert.Empty(t, result.UID)
	assert.Empty(t, result.OrganizationID)
	assert.Empty(t, result.TenantID)
}

func resetTokenForTest(_ *testing.T, token string) func() {
	original := drapi.GetToken()

	drapi.SetToken(token)

	return func() {
		drapi.SetToken(original)
	}
}

// countAccountInfoCalls points the config at a server that answers account
// info with status and returns a pointer to the number of requests it served.
func countAccountInfoCalls(t *testing.T, status int) *int {
	t.Helper()

	testutil.SetXDGEnv(t, "XDG_CONFIG_HOME", t.TempDir())

	calls := 0

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/api/v2/account/info/", r.URL.Path)

		calls++

		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)

	t.Cleanup(viperx.Reset)
	t.Cleanup(resetTokenForTest(t, "test-token"))

	viperx.Set(config.DataRobotURL, server.URL+"/api/v2")
	viperx.Set(config.DataRobotAPIKey, "test-token")

	return &calls
}

func TestRetrieveAccountInfo_NotFoundIsCached(t *testing.T) {
	calls := countAccountInfoCalls(t, http.StatusNotFound)

	_, err := retrieveAccountInfo()
	require.Error(t, err)

	_, err = retrieveAccountInfo()
	require.Error(t, err)

	assert.Equal(t, 1, *calls)
}

func TestRetrieveAccountInfo_NotFoundCacheDroppedOnTokenChange(t *testing.T) {
	calls := countAccountInfoCalls(t, http.StatusNotFound)

	_, err := retrieveAccountInfo()
	require.Error(t, err)

	viperx.Set(config.DataRobotAPIKey, "other-token")

	_, err = retrieveAccountInfo()
	require.Error(t, err)

	assert.Equal(t, 2, *calls)
}

func TestRetrieveAccountInfo_ServerErrorIsNotCached(t *testing.T) {
	calls := countAccountInfoCalls(t, http.StatusInternalServerError)

	_, err := retrieveAccountInfo()
	require.Error(t, err)

	_, err = retrieveAccountInfo()
	require.Error(t, err)

	assert.Equal(t, 2, *calls)
}
