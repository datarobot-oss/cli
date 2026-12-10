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

package check

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckCLICredentials_QuotedEndpointNamesEndpointNotToken(t *testing.T) {
	// Reproduces the `$(dr auth export)` footgun: DATAROBOT_ENDPOINT carries
	// literal surrounding quotes. config.VerifyToken fails fast at url.Parse
	// (no network), so checkCLICredentials must report the endpoint as invalid
	// rather than misattributing the failure to the token.
	t.Setenv("DATAROBOT_ENDPOINT", "'https://staging.datarobot.com/api/v2'")
	t.Setenv("DATAROBOT_API_TOKEN", "dummy-token")

	var buf bytes.Buffer

	valid := checkCLICredentials(context.Background(), &buf)

	require.False(t, valid)
	assert.Contains(t, buf.String(), "DATAROBOT_ENDPOINT environment variable is invalid")
	assert.NotContains(t, buf.String(), "DATAROBOT_API_TOKEN environment variable is invalid or expired")
}

// The stored-credentials leg must say whose credentials it is evaluating
// (root-level vs an explicitly selected profile) and keep that selection in
// the suggested recovery commands, so the advice can be copied verbatim
// (ALIFE-735). The viper values stand in for the profile overlay that
// applyProfile installs in the real flow.
func TestCheckCLICredentials_NamesSelectionInAdvice(t *testing.T) {
	cases := []struct {
		name            string
		profile         string
		endpoint        string
		token           string
		wantContains    []string
		wantNotContains []string
	}{
		{
			name: "omitted selection names the root-level credentials with bare advice",
			wantContains: []string{
				"root-level",
				"dr auth set-url to configure",
				"dr auth login to authenticate",
			},
			wantNotContains: []string{"--profile"},
		},
		{
			name:     "endpoint-only profile is named with a login --profile suggestion",
			profile:  "endpoint-only",
			endpoint: "https://east.dummy.invalid/api/v2",
			wantContains: []string{
				`profile "endpoint-only"`,
				"dr auth login --profile endpoint-only",
			},
		},
		{
			name:    "token-only profile is named with a set-url --profile suggestion",
			profile: "west",
			token:   "stored-token",
			wantContains: []string{
				`profile "west"`,
				"dr auth set-url --profile west",
			},
		},
		{
			name:    "explicit default suggests login --profile default",
			profile: "default",
			wantContains: []string{
				`profile "default"`,
				"dr auth login --profile default",
			},
		},
		{
			name:    "profile name is normalized in output and advice",
			profile: " East ",
			wantContains: []string{
				`profile "east"`,
				"dr auth login --profile east",
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("DATAROBOT_ENDPOINT", "")
			t.Setenv("DATAROBOT_API_ENDPOINT", "")
			t.Setenv("DATAROBOT_API_TOKEN", "")

			viperx.Reset()

			viperx.Set(config.DataRobotURL, c.endpoint)
			viperx.Set(config.DataRobotAPIKey, c.token)

			if c.profile != "" {
				viperx.Set(config.ProfileKey, c.profile)
			}

			t.Cleanup(viperx.Reset)

			var buf bytes.Buffer

			valid := checkCLICredentials(context.Background(), &buf)

			require.False(t, valid)

			for _, want := range c.wantContains {
				assert.Contains(t, buf.String(), want)
			}

			for _, notWant := range c.wantNotContains {
				assert.NotContains(t, buf.String(), notWant)
			}
		})
	}
}

// The stored-profile leg blames the token only on a real 401; 403 reports the
// account lacking access, and other statuses blame the instance.
func TestCheckCLICredentials_ClassifiesStoredProfileStatus(t *testing.T) {
	cases := []struct {
		name            string
		status          int
		wantContains    string
		wantNotContains string
	}{
		{"401 blames the token", http.StatusUnauthorized, "No valid API key found", ""},
		{"403 reports lacking access", http.StatusForbidden, "lacks API access", "No valid API key found"},
		{"404 blames the instance", http.StatusNotFound, "answered HTTP 404", "No valid API key found"},
		{"503 blames the instance", http.StatusServiceUnavailable, "answered HTTP 503", "No valid API key found"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
			}))
			t.Cleanup(server.Close)

			t.Setenv("DATAROBOT_ENDPOINT", "")
			t.Setenv("DATAROBOT_API_ENDPOINT", "")
			t.Setenv("DATAROBOT_API_TOKEN", "")

			viperx.Reset()
			viperx.Set(config.DataRobotURL, server.URL+"/api/v2")
			viperx.Set(config.DataRobotAPIKey, "stored-token")
			t.Cleanup(viperx.Reset)

			var buf bytes.Buffer

			valid := checkCLICredentials(context.Background(), &buf)

			require.False(t, valid)
			assert.Contains(t, buf.String(), c.wantContains)

			if c.wantNotContains != "" {
				assert.NotContains(t, buf.String(), c.wantNotContains)
			}
		})
	}
}

// A fresh install (no stored endpoint or token) keeps the dr auth login advice
// instead of misreporting the empty endpoint as a bad URL.
func TestCheckCLICredentials_FreshInstallKeepsLoginAdvice(t *testing.T) {
	t.Setenv("DATAROBOT_ENDPOINT", "")
	t.Setenv("DATAROBOT_API_ENDPOINT", "")
	t.Setenv("DATAROBOT_API_TOKEN", "")

	viperx.Reset()
	viperx.Set(config.DataRobotURL, "")
	viperx.Set(config.DataRobotAPIKey, "")
	t.Cleanup(viperx.Reset)

	var buf bytes.Buffer

	valid := checkCLICredentials(context.Background(), &buf)

	require.False(t, valid)
	assert.Contains(t, buf.String(), "No valid API key found")
	assert.NotContains(t, buf.String(), "missing URL scheme")
}

// The '.env' leg used to blame the token for every non-200; now 401 blames the
// token, 403 reports lacking access, and other statuses blame the instance.
func TestVerifyDotenvToken_ClassifiesStatus(t *testing.T) {
	cases := []struct {
		name            string
		status          int
		wantContains    string
		wantNotContains string
	}{
		{"401 blames the token", http.StatusUnauthorized, "DATAROBOT_API_TOKEN in '.env' is invalid or expired", ""},
		{"403 reports lacking access", http.StatusForbidden, "lacks API access", "is invalid or expired"},
		{"404 blames the instance", http.StatusNotFound, "answered HTTP 404", "is invalid or expired"},
		{"503 blames the instance", http.StatusServiceUnavailable, "answered HTTP 503", "is invalid or expired"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(c.status)
			}))
			t.Cleanup(server.Close)

			var buf bytes.Buffer

			valid := verifyDotenvToken(context.Background(), &buf, server.URL+"/api/v2", "some-token")

			require.False(t, valid)
			assert.Contains(t, buf.String(), c.wantContains)

			if c.wantNotContains != "" {
				assert.NotContains(t, buf.String(), c.wantNotContains)
			}
		})
	}
}

// blockedServer accepts connections and never answers, standing in for an
// unreachable host (VPN down, stale endpoint). If a cancelled context does not
// reach the request, the call can only end at the 30s client timeout — which
// is exactly the hang issue #1147 reports — so the deadline below fails long
// before that, turning "context was threaded" into an observable assertion.
func blockedServer(t *testing.T) *httptest.Server {
	t.Helper()

	release := make(chan struct{})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release
	}))

	t.Cleanup(func() {
		close(release)
		server.Close()
	})

	return server
}

// A cancelled context must abort the env-credentials request immediately and
// read as "Interrupted.", not as a network or token verdict.
func TestCheckCLICredentials_CancelledContextAbortsTheRequest(t *testing.T) {
	server := blockedServer(t)

	t.Setenv("DATAROBOT_ENDPOINT", server.URL+"/api/v2")
	t.Setenv("DATAROBOT_API_TOKEN", "dummy-token")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var buf bytes.Buffer

	start := time.Now()

	valid := checkCLICredentials(ctx, &buf)

	assert.False(t, valid)
	assert.Contains(t, buf.String(), "Interrupted.")
	assert.NotContains(t, buf.String(), "Check your network")
	assert.Less(t, time.Since(start), 5*time.Second, "a cancelled context must not wait out the request timeout")
}

// Same contract for the '.env' leg: cancellation aborts the request and is
// never misreported as bad credentials or a bad network.
func TestVerifyDotenvToken_CancelledContextAbortsTheRequest(t *testing.T) {
	server := blockedServer(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var buf bytes.Buffer

	start := time.Now()

	valid := verifyDotenvToken(ctx, &buf, server.URL+"/api/v2", "some-token")

	assert.False(t, valid)
	assert.Contains(t, buf.String(), "Interrupted.")
	assert.NotContains(t, buf.String(), "is invalid or expired")
	assert.Less(t, time.Since(start), 5*time.Second, "a cancelled context must not wait out the request timeout")
}
