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

package drapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// resetTokenCache clears the package-level token cache so tests don't leak
// state into each other. The `token` and `errToken` variables are defined in
// get.go; errToken must be reset alongside token or a cached resolve failure
// from one test would fail every later test that resolves.
func resetTokenCache(t *testing.T) {
	t.Helper()

	prevToken := token
	prevErr := errToken

	token = ""
	errToken = nil

	t.Cleanup(func() {
		token = prevToken
		errToken = prevErr
	})
}

// withSkipAuth installs a deterministic token in viper and turns on
// --skip-auth so resolveToken returns immediately without hitting the
// network. Returns the token that was installed for assertion.
func withSkipAuth(t *testing.T, value string) string {
	t.Helper()

	prevSkip := viperx.GetBool(config.SkipAuthKey)
	prevKey := viperx.GetString(config.DataRobotAPIKey)

	viperx.Set(config.SkipAuthKey, true)
	viperx.Set(config.DataRobotAPIKey, value)

	t.Cleanup(func() {
		viperx.Set(config.SkipAuthKey, prevSkip)
		viperx.Set(config.DataRobotAPIKey, prevKey)
	})

	return value
}

func TestNewHTTPClient(t *testing.T) {
	tests := []struct {
		name    string
		timeout time.Duration
		want    time.Duration
	}{
		{name: "positive timeout passes through", timeout: 7 * time.Second, want: 7 * time.Second},
		{name: "zero timeout clamps to default", timeout: 0, want: DefaultClientTimeout},
		{name: "negative timeout clamps to default", timeout: -5 * time.Second, want: DefaultClientTimeout},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := NewHTTPClient(tt.timeout)
			require.NotNil(t, c)
			assert.Equal(t, tt.want, c.Timeout)
		})
	}
}

func TestDefaultClientTimeout(t *testing.T) {
	// Spot-check the constant — guards against accidental changes that
	// would slow down or speed up every API call.
	assert.Equal(t, 30*time.Second, DefaultClientTimeout)
}

func TestGetToken_ResolvesAndMemoizes(t *testing.T) {
	resetTokenCache(t)
	withSkipAuth(t, "abc123")

	got, err := getToken()
	require.NoError(t, err)
	assert.Equal(t, "abc123", got)

	// Mutating viper after the cache is populated should NOT change what
	// getToken returns — the value is memoized for the lifetime of the
	// process.
	viperx.Set(config.DataRobotAPIKey, "different")

	cached, err := getToken()
	require.NoError(t, err)
	assert.Equal(t, "abc123", cached)
}

func TestAuthorizeRequest_SetsExpectedHeaders(t *testing.T) {
	resetTokenCache(t)
	withSkipAuth(t, "shhh")

	req, err := http.NewRequest(http.MethodGet, "http://example/api/v2/foo", nil)
	require.NoError(t, err)

	require.NoError(t, AuthorizeRequest(req))

	assert.Equal(t, "Bearer shhh", req.Header.Get("Authorization"))
	assert.NotEmpty(t, req.Header.Get("User-Agent"))
}

func TestAuthorizeRequest_DoesNotConsumeBody(t *testing.T) {
	resetTokenCache(t)
	withSkipAuth(t, "shhh")

	req, err := http.NewRequest(http.MethodPost, "http://example/api/v2/foo",
		io.NopCloser(strings.NewReader("payload")))
	require.NoError(t, err)

	require.NoError(t, AuthorizeRequest(req))

	// Body must still be readable after AuthorizeRequest — this is the
	// invariant that makes it safe for multipart uploads.
	body, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	assert.Equal(t, "payload", string(body))
}

// TestTokenAccessorsAreGuarded drives SetToken and GetToken against getToken
// concurrently. All three touch the same package global, and getToken is
// reached from two goroutines whenever GetLLMsAndDeployed runs, so a re-auth
// path calling SetToken mid-fetch must not race the readers. Only fails under
// -race, which is how the suite runs.
func TestTokenAccessorsAreGuarded(t *testing.T) {
	resetTokenCache(t)
	want := withSkipAuth(t, "concurrent-token")

	var wg sync.WaitGroup

	for range 8 {
		wg.Add(3)

		go func() { defer wg.Done(); SetToken(want) }()
		go func() { defer wg.Done(); _ = GetToken() }()

		go func() {
			defer wg.Done()

			got, err := getToken()
			assert.NoError(t, err)
			assert.Equal(t, want, got)
		}()
	}

	wg.Wait()

	assert.Equal(t, want, GetToken())
}

// verifyServer is a VerifyToken stand-in: an httptest server counting the
// probes it received and answering codes in sequence (the last code repeats).
type verifyServer struct {
	*httptest.Server

	requests int
}

func newVerifyServer(t *testing.T, codes ...int) *verifyServer {
	t.Helper()

	vs := &verifyServer{}
	vs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		vs.requests++

		code := codes[len(codes)-1]
		if vs.requests <= len(codes) {
			code = codes[vs.requests-1]
		}

		w.WriteHeader(code)
	}))
	t.Cleanup(vs.Close)

	prevURL := viperx.GetString(config.DataRobotURL)
	prevKey := viperx.GetString(config.DataRobotAPIKey)

	viperx.Set(config.DataRobotURL, vs.URL+"/api/v2")
	viperx.Set(config.DataRobotAPIKey, "some-token")

	t.Cleanup(func() {
		viperx.Set(config.DataRobotURL, prevURL)
		viperx.Set(config.DataRobotAPIKey, prevKey)
	})

	return vs
}

// TestGetToken_MemoizesDefinitiveRejection confirms a 401 from the VerifyToken
// probe is cached: repeated getToken calls with the same credentials return
// the same error without another probe. The server would answer 200 from the
// second request on, so a re-probe would show up as a success.
func TestGetToken_MemoizesDefinitiveRejection(t *testing.T) {
	resetTokenCache(t)

	vs := newVerifyServer(t, http.StatusUnauthorized, http.StatusOK)

	for range 3 {
		cached, err := getToken()
		require.Error(t, err)
		assert.Empty(t, cached)
	}

	assert.Equal(t, 1, vs.requests)
}

// TestGetToken_ReprobesWhenTokenChanges is the setup-wizard login loop: the
// wizard rewrites the stored key in viper after a 401 without calling
// SetToken. The cached rejection judged the old key, so the next getToken must
// probe again and succeed with the new one.
func TestGetToken_ReprobesWhenTokenChanges(t *testing.T) {
	resetTokenCache(t)

	vs := newVerifyServer(t, http.StatusUnauthorized, http.StatusOK)

	_, err := getToken()
	require.Error(t, err)
	assert.Equal(t, 1, vs.requests)

	viperx.Set(config.DataRobotAPIKey, "recovered-token")

	got, err := getToken()
	require.NoError(t, err)
	assert.Equal(t, "recovered-token", got)
	assert.Equal(t, 2, vs.requests)
}

// TestGetToken_ReprobesWhenEndpointChanges confirms the verdict is also tied
// to the endpoint: the same key pointed at another instance is a different
// credential and gets its own probe.
func TestGetToken_ReprobesWhenEndpointChanges(t *testing.T) {
	resetTokenCache(t)

	rejecting := newVerifyServer(t, http.StatusUnauthorized)

	_, err := getToken()
	require.Error(t, err)
	assert.Equal(t, 1, rejecting.requests)

	accepting := newVerifyServer(t, http.StatusOK)

	got, err := getToken()
	require.NoError(t, err)
	assert.Equal(t, "some-token", got)
	assert.Equal(t, 1, accepting.requests)
	assert.Equal(t, 1, rejecting.requests)
}

// TestSetToken_ClearsCachedRejection confirms SetToken still drops a cached
// verdict explicitly even when the credentials are unchanged, so the next
// getToken probes again and recovers.
func TestSetToken_ClearsCachedRejection(t *testing.T) {
	resetTokenCache(t)

	vs := newVerifyServer(t, http.StatusUnauthorized, http.StatusOK)

	_, err := getToken()
	require.Error(t, err)

	SetToken("")

	got, err := getToken()
	require.NoError(t, err)
	assert.Equal(t, "some-token", got)
	assert.Equal(t, 2, vs.requests)
}

// TestGetToken_DoesNotCacheTransientFailures confirms a transient probe
// failure (here a 500) is returned uncached: the next getToken probes again
// and succeeds once the server recovers, instead of replaying the blip for
// the process's remaining lifetime.
func TestGetToken_DoesNotCacheTransientFailures(t *testing.T) {
	resetTokenCache(t)

	vs := newVerifyServer(t, http.StatusInternalServerError, http.StatusOK)

	_, err := getToken()
	require.Error(t, err)
	assert.Equal(t, 1, vs.requests)

	got, err := getToken()
	require.NoError(t, err)
	assert.Equal(t, "some-token", got)
	assert.Equal(t, 2, vs.requests)
}

// TestGetToken_DoesNotCacheMissingCredentials confirms a resolve that failed
// before reaching the server (no endpoint, empty token — VerifyToken rejects
// it offline) is returned uncached: the config can change under it (the login
// flow rewrites it mid-process), so the next getToken re-resolves instead of
// replaying the stale failure.
func TestGetToken_DoesNotCacheMissingCredentials(t *testing.T) {
	resetTokenCache(t)

	// No endpoint, no token: VerifyToken rejects the empty token before any
	// network I/O, so this failure is deterministic and offline.
	viperx.Reset()
	t.Cleanup(viperx.Reset)

	_, err := getToken()
	require.Error(t, err)

	// Make the config resolvable; the fresh resolve must win.
	want := withSkipAuth(t, "recovered-token")

	got, err := getToken()
	require.NoError(t, err)
	assert.Equal(t, want, got)
}
