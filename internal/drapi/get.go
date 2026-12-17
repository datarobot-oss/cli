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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/log"
)

// HTTPError is returned by Get when the server responds with a non-200 status code.
// Callers can extract the status code with errors.As to make decisions without string matching.
type HTTPError struct {
	StatusCode int
	URL        string

	// Detail is a best-effort, caller-parsed human-readable message (see
	// workload/apiclient.LiftDetail) — not a structural guarantee. It comes
	// back empty for reasons that have nothing to do with whether the
	// request actually failed: the API's envelope shape, a proxy in the
	// middle, a truncated body, even the caller's locale. Branch decisions
	// on StatusCode, which the server always sets; use Detail for display
	// only.
	Detail string

	// Body is up to 512 bytes of the error response, raw and uninterpreted.
	// DataRobot's APIs do not agree on an error envelope (FastAPI services
	// answer {"detail": ...}, the drflask Public API {"message": ...}, a
	// proxy plain text), so drapi carries the bytes and a caller that knows
	// its API's shape reads meaning into them — e.g. workload/apiclient.
	Body []byte
}

// Error implements the error interface for HTTPError. Both shapes carry the
// URL: a message like "Internal server error" identifies nothing without the
// endpoint it came from.
func (e *HTTPError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("HTTP %d %s: %s (url: %s)", e.StatusCode, http.StatusText(e.StatusCode), e.Detail, e.URL)
	}

	return fmt.Sprintf("HTTP error: %d %s (url: %s)", e.StatusCode, http.StatusText(e.StatusCode), e.URL)
}

// token is the cached API token. Every read and write takes tokenMu (declared
// in client.go), including the accessors below: GetLLMsAndDeployed fetches two
// endpoints at once, so a refresh path calling SetToken mid-fetch would race
// the readers.
var token string

// errToken caches the server's verdict on the configured credential
// alongside token. When the credential is bad, every config.GetAPIKey call
// backs an API request with a VerifyToken probe of /api/v2/version/ —
// memoizing the verdict turns that per-call probe into a single one for the
// process lifetime. Only definitive verdicts are cached (see
// definitiveTokenFailure): a transient failure is returned uncached, so the
// next call probes again instead of replaying a blip for the process's
// remaining lifetime. Like token, every access takes tokenMu.
//
// The verdict is only valid for the credentials it was reached with, recorded
// in errTokenFor. getToken drops it as soon as the configured endpoint or
// token differs, so a login that rewrites the config in-process (the setup
// wizard, `dr auth login`, environment credentials) recovers on its own
// without every such path remembering to call SetToken. SetToken still
// clears it explicitly, for an injected fresh token or a test seam.
var errToken error

// errTokenFor identifies the credentials errToken was a verdict on.
var errTokenFor credentialsID

// credentialsID identifies the endpoint and token that config.GetAPIKey
// verifies. The token is held as a hash so a cached verdict never keeps a
// second copy of the raw key.
//
// TODO(ALIFE-2508): internal/telemetry's accountCache keys its cache the same
// way (endpoint plus token fingerprint). Unify the two behind one helper in
// config.
type credentialsID struct {
	endpoint    string
	fingerprint string
}

// currentCredentials returns the credentials config.GetAPIKey would verify
// right now. It reads the raw configured endpoint, not config.GetBaseURL(),
// because GetAPIKey probes that raw value: two spellings GetBaseURL
// normalizes to the same host are still distinct probes.
func currentCredentials() credentialsID {
	id := credentialsID{endpoint: viperx.GetString(config.DataRobotURL)}

	if key := viperx.GetString(config.DataRobotAPIKey); key != "" {
		sum := sha256.Sum256([]byte(key))
		id.fingerprint = hex.EncodeToString(sum[:])
	}

	return id
}

// definitiveTokenFailure reports whether a token-resolve failure is the
// server's verdict on the credential itself. A 401 rejects the token and a
// 403 authenticates it but refuses access, so neither can succeed by
// retrying, and the probe that produced the verdict is worth memoizing.
// Everything else — transport errors, timeouts, 429 and 5xx responses, or a
// credential that is not configured yet — can change from one call to the
// next (the login flow rewrites the config mid-process, a server recovers),
// so those failures are returned uncached and the next call probes again.
func definitiveTokenFailure(err error) bool {
	var statusErr *config.HTTPStatusError

	if !errors.As(err, &statusErr) {
		return false
	}

	return statusErr.StatusCode == http.StatusUnauthorized ||
		statusErr.StatusCode == http.StatusForbidden
}

// GetToken returns the current cached API token.
func GetToken() string {
	tokenMu.Lock()
	defer tokenMu.Unlock()

	return token
}

// SetToken sets the cached API token.
func SetToken(value string) {
	tokenMu.Lock()
	defer tokenMu.Unlock()

	token = value

	// A newly injected token deserves a fresh verification attempt; drop any
	// cached resolve failure so it cannot outlive the token it failed for.
	errToken = nil
}

// resolveToken returns the API token used for outbound requests.
// When --skip-auth (or DATAROBOT_CLI_SKIP_AUTH) is active we trust whatever
// is in viper without contacting the server, so local development against
// stub APIs that don't implement /version/ still works.
func resolveToken() (string, error) {
	if viperx.GetBool(config.SkipAuthKey) {
		return viperx.GetString(config.DataRobotAPIKey), nil
	}

	return config.GetAPIKey(context.Background())
}

// Get sends a GET request. timeout optionally overrides DefaultClientTimeout;
// omitted, or ≤0, falls back to it (see NewHTTPClient).
func Get(url, info string, timeout ...time.Duration) (*http.Response, error) {
	var t time.Duration
	if len(timeout) > 0 {
		t = timeout[0]
	}

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	if err = AuthorizeRequest(req); err != nil {
		return nil, err
	}

	if info != "" {
		log.Debugf("Fetching %s from: %s", info, url)
	}

	log.Debug("Request Info: \n" + config.RedactedReqInfo(req))

	resp, err := NewHTTPClient(t).Do(req)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		// Keep the start of the body, as the write helpers do: a caller that knows
		// its API's error shape reads meaning into it (see HTTPError.Body).
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		resp.Body.Close()

		return nil, &HTTPError{StatusCode: resp.StatusCode, URL: url, Body: body}
	}

	return resp, err
}

// GetJSON is Get with the response body decoded into v. timeout forwards to Get.
func GetJSON(url, info string, v any, timeout ...time.Duration) error {
	resp, err := Get(url, info, timeout...)
	if err != nil {
		return err
	}

	defer resp.Body.Close()

	return json.NewDecoder(resp.Body).Decode(&v)
}
