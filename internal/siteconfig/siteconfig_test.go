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

package siteconfig

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useServer points the CLI's configured install at a test server that holds a
// token, so a test can see whether the read sends it.
func useServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(handler)

	viperx.Reset()
	viperx.Set(config.DataRobotURL, srv.URL)
	viperx.Set(config.DataRobotAPIKey, "test-token")
	viperx.Set(config.SkipAuthKey, true)

	t.Cleanup(func() {
		srv.Close()
		viperx.Reset()
	})

	return srv
}

func serve(t *testing.T, status int, body string) {
	t.Helper()

	useServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	})
}

func TestRead_PicksTheKeysItNames(t *testing.T) {
	serve(t, http.StatusOK, `{
		"RELEASE_VERSION": "11.12.0",
		"EXTERNAL_WEB_SERVER_URL": "https://dr.example.com",
		"IS_ENTERPRISE": true,
		"CUSTOM_APP_DEFAULT_RESOURCE_BUNDLE": "cpu.xlarge",
		"SOMETHING_ELSE": "ignored"
	}`)

	cfg, err := Read(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "11.12.0", cfg.ReleaseVersion)
	assert.Equal(t, "https://dr.example.com", cfg.ExternalWebServerURL)
	assert.Equal(t, "cpu.xlarge", cfg.CustomAppDefaultResourceBundle)
	require.NotNil(t, cfg.IsEnterprise)
	assert.True(t, *cfg.IsEnterprise)
}

func TestRead_LeavesAMissingKeyUnset(t *testing.T) {
	serve(t, http.StatusOK, `{"RELEASE_VERSION": "11.12.0"}`)

	cfg, err := Read(context.Background())

	require.NoError(t, err)
	assert.Nil(t, cfg.IsEnterprise)
	assert.Empty(t, cfg.CustomAppDefaultResourceBundle)
	assert.Empty(t, cfg.ExternalWebServerURL)
}

func TestRead_SendsNoTokenAlthoughOneIsConfigured(t *testing.T) {
	var got string

	useServer(t, func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("Authorization")

		_, _ = io.WriteString(w, `{}`)
	})

	_, err := Read(context.Background())

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestRead_CleansEveryStringTheInstallSupplies(t *testing.T) {
	serve(t, http.StatusOK, `{
		"RELEASE_VERSION": "11.12.0\u001b[31m",
		"EXTERNAL_WEB_SERVER_URL": "https://dr.example.com\u202e/",
		"CUSTOM_APP_DEFAULT_RESOURCE_BUNDLE": "cpu\nxlarge"
	}`)

	cfg, err := Read(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "11.12.0[31m", cfg.ReleaseVersion)
	assert.Equal(t, "https://dr.example.com/", cfg.ExternalWebServerURL)
	assert.Equal(t, "cpu xlarge", cfg.CustomAppDefaultResourceBundle)
}

func TestRead_ReportsTheStatusAndBodyOfARefusal(t *testing.T) {
	serve(t, http.StatusForbidden, `{"message":"login required"}`)

	_, err := Read(context.Background())

	var refused *StatusError

	require.ErrorAs(t, err, &refused)
	assert.Equal(t, http.StatusForbidden, refused.StatusCode)
	assert.JSONEq(t, `{"message":"login required"}`, refused.Body)
	assert.Contains(t, err.Error(), "HTTP 403")
}

func TestRead_ReportsAPageThatIsNotJSON(t *testing.T) {
	serve(t, http.StatusOK, `<html>login</html>`)

	_, err := Read(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "not JSON")
}

func TestRead_RefusesAResponseOverTheSizeCap(t *testing.T) {
	serve(t, http.StatusOK, `{"RELEASE_VERSION": "`+strings.Repeat("a", maxBodyBytes)+`"}`)

	_, err := Read(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "larger than")
}

func TestRead_RefusesARedirectToAnotherOrigin(t *testing.T) {
	var reached atomic.Bool

	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Store(true)

		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(other.Close)

	useServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusFound) //nolint:gosec // the test server redirects on purpose
	})

	_, err := Read(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "redirect")
	assert.False(t, reached.Load(), "the redirect target must not receive a request")
}

func TestRead_CleansTheStringsOfAnAnswerItCannotFullyDecode(t *testing.T) {
	serve(t, http.StatusOK, `{
		"RELEASE_VERSION": "11.12.0\u001b[31m",
		"EXTERNAL_WEB_SERVER_URL": "https://dr.example.com\u202e/",
		"IS_ENTERPRISE": "yes"
	}`)

	cfg, err := Read(context.Background())

	require.Error(t, err)
	assert.Equal(t, "11.12.0[31m", cfg.ReleaseVersion)
	assert.Equal(t, "https://dr.example.com/", cfg.ExternalWebServerURL)
}

func TestRead_AcceptsAResponseOfExactlyTheSizeCap(t *testing.T) {
	serve(t, http.StatusOK, `{}`+strings.Repeat(" ", maxBodyBytes-2))

	_, err := Read(context.Background())

	require.NoError(t, err)
}

func TestRead_ReportsAnEmptyAnswerAsNotJSON(t *testing.T) {
	serve(t, http.StatusOK, ``)

	_, err := Read(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "not JSON")
}

func TestRead_ReportsAnAnswerThatBreaksOffMidBody(t *testing.T) {
	useServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "100")

		_, _ = io.WriteString(w, `{"RELEASE_VERSION": "11.1`)
	})

	cfg, err := Read(context.Background())

	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	assert.Empty(t, cfg.ReleaseVersion)
}

func TestRead_KeepsOnlyTheStartOfARefusalBody(t *testing.T) {
	serve(t, http.StatusInternalServerError, strings.Repeat("a", errorBodyBytes+100))

	_, err := Read(context.Background())

	var refused *StatusError

	require.ErrorAs(t, err, &refused)
	assert.Len(t, refused.Body, errorBodyBytes)
}

func TestRead_FollowsARedirectWithinTheSameOrigin(t *testing.T) {
	useServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/config" {
			http.Redirect(w, r, "/config/", http.StatusFound)

			return
		}

		_, _ = io.WriteString(w, `{"RELEASE_VERSION": "11.12.0"}`)
	})

	cfg, err := Read(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "11.12.0", cfg.ReleaseVersion)
}

func TestRead_StopsAfterTooManyRedirects(t *testing.T) {
	useServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.URL.Path+"x", http.StatusFound) //nolint:gosec // the test server redirects on purpose
	})

	_, err := Read(context.Background())

	require.Error(t, err)
	assert.Contains(t, err.Error(), "too many redirects")
}

func TestRead_FailsWithoutAnEndpoint(t *testing.T) {
	viperx.Reset()
	t.Cleanup(viperx.Reset)

	_, err := Read(context.Background())

	require.Error(t, err)

	var refused *StatusError

	assert.NotErrorAs(t, err, &refused)
}
