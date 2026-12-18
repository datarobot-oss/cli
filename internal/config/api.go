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
	"errors"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"

	"github.com/datarobot/cli/internal/version"
	"github.com/spf13/viper"
)

const DRAPIURLSuffix = "/api/v2"

var ErrInvalidURL = errors.New("Invalid URL.")

// SchemeHostOnly takes a URL like: https://app.datarobot.com/api/v2 and just
// returns https://app.datarobot.com (no trailing slash). Credentials in the
// URL (user:password@) are dropped, so the result is safe to print.
//
// A bare hostname without a scheme (e.g. "app.datarobot.com") is also accepted
// and defaults to the https scheme, so "app.datarobot.com" is treated the same
// as "https://app.datarobot.com".
func SchemeHostOnly(longURL string) (string, error) {
	longURL = strings.TrimSpace(longURL)

	// Default to https when no scheme is provided so that a bare hostname is
	// accepted in addition to a full URL.
	if longURL != "" && !strings.Contains(longURL, "://") {
		longURL = "https://" + longURL
	}

	parsedURL, err := url.Parse(longURL)
	if err != nil {
		return "", err
	}

	if parsedURL.Host == "" {
		return "", ErrInvalidURL
	}

	parsedURL.User, parsedURL.Path, parsedURL.RawQuery, parsedURL.Fragment = nil, "", "", ""

	return parsedURL.String(), nil
}

// unsupportedSchemeError wraps ErrInvalidURL so the pickers re-ask instead of aborting.
type unsupportedSchemeError struct{ scheme string }

func (e *unsupportedSchemeError) Error() string {
	return fmt.Sprintf("unsupported URL scheme %q, use https://", e.scheme)
}

func (e *unsupportedSchemeError) Unwrap() error { return ErrInvalidURL }

// invalidURLError echoes the input as typed. SchemeHostOnly's own parse error
// names the https:// it prepends, which the user never wrote.
type invalidURLError struct{ raw string }

func (e *invalidURLError) Error() string {
	return fmt.Sprintf("Invalid URL %q. Use a host like app.datarobot.com or a full http(s):// URL.", e.raw)
}

func (e *invalidURLError) Unwrap() error { return ErrInvalidURL }

var schemePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*$`)

// userBaseURL normalizes a URL the user typed (or a picker shortcut) to an
// http(s) scheme and host. Every failure wraps ErrInvalidURL so pickers re-ask.
func userBaseURL(raw string) (string, error) {
	resolved := urlFromShortcut(raw)

	baseURL, err := SchemeHostOnly(resolved)
	if err != nil {
		// Checked first so file:///etc/passwd gets the scheme message, not a host one.
		scheme, _, found := strings.Cut(strings.TrimSpace(resolved), "://")
		if found && schemePattern.MatchString(scheme) {
			if schemeErr := RequireHTTPScheme(strings.ToLower(scheme) + "://"); schemeErr != nil {
				return "", schemeErr
			}
		}

		return "", &invalidURLError{raw: strings.TrimSpace(raw)}
	}

	if err := RequireHTTPScheme(baseURL); err != nil {
		return "", err
	}

	return baseURL, nil
}

// RequireHTTPScheme rejects a normalized base URL that is not http or https.
// SchemeHostOnly stays scheme-agnostic because export and GetBaseURL share it.
func RequireHTTPScheme(baseURL string) error {
	if scheme, _, _ := strings.Cut(baseURL, "://"); scheme != "http" && scheme != "https" {
		return &unsupportedSchemeError{scheme}
	}

	return nil
}

func GetBaseURL() string {
	if endpoint := viper.GetString(DataRobotURL); endpoint != "" {
		if newURL, err := SchemeHostOnly(endpoint); err == nil {
			return newURL
		}
	}

	return ""
}

func GetEndpointURL(endpoint string) (string, error) {
	baseURL := GetBaseURL()
	if baseURL == "" {
		return "", errors.New("Empty URL.")
	}

	return baseURL + endpoint, nil
}

func GetUserAgentHeader() string {
	return version.GetAppNameVersionText()
}

// apiConsumerTrace holds the dot-notation command path set at startup.
// Example: "datarobot.cli.templates.setup".
var apiConsumerTrace string

// SetAPIConsumerTrace stores the dot-notation trace value for the running command.
// Called once during PersistentPreRunE with the result of CommandPathToTrace.
func SetAPIConsumerTrace(trace string) {
	apiConsumerTrace = trace
}

// GetAPIConsumerTrace returns the dot-notation trace value for the running command.
// Falls back to "datarobot.cli" if SetAPIConsumerTrace has not been called.
func GetAPIConsumerTrace() string {
	if apiConsumerTrace == "" {
		return "datarobot.cli"
	}

	return apiConsumerTrace
}

// CommandPathToTrace converts a cobra command path (e.g. "dr templates setup")
// to the canonical dot-notation trace format (e.g. "datarobot.cli.templates.setup").
func CommandPathToTrace(commandPath string) string {
	parts := strings.Fields(commandPath)
	if len(parts) == 0 {
		return "datarobot.cli"
	}

	parts[0] = "datarobot.cli"

	return strings.Join(parts, ".")
}

// IsAPIConsumerTrackingEnabled returns true if the X-DataRobot-Api-Consumer-Trace
// header should be sent with API requests. Controlled by the
// DATAROBOT_API_CONSUMER_TRACKING_ENABLED environment variable (default: true).
func IsAPIConsumerTrackingEnabled() bool {
	return viper.GetBool(APIConsumerTrackingEnabled)
}

// RedactedReqInfo renders a request for the debug log: method, URL and headers,
// with Authorization masked. It deliberately does NOT include the request body.
//
// Two reasons, both learned the hard way:
//
//  1. Bodies are not safely redactable. RedactSecretFields below is keyed on
//     field *names*, which is sound for DataRobot's own endpoints where the
//     schema is known -- but `dr pipeline input create` sends arbitrary
//     user-authored JSON, and that is exactly where data-source credentials
//     live. A secret under any key the regexp does not list (api_key,
//     credentials, db_password) would land in the debug log in the clear,
//     permanently. A redactor that has to recognise a secret will one day fail
//     to; the fix is not to log the body at all.
//  2. DumpRequestOut(req, true) *drains* req.Body, so every caller that logged
//     a request then had to re-arm the body before sending it or the server
//     received an empty payload. A bodyless dump never touches Body, which
//     removes that hazard class outright.
//
// Request bodies rarely earn their place in a debug log; headers, method and
// URL carry almost all of the diagnostic value.
func RedactedReqInfo(req *http.Request) string {
	// Clone so masking the Authorization header cannot affect the real request.
	dumpReq := req.Clone(req.Context())
	if auth := dumpReq.Header.Get("Authorization"); auth != "" {
		dumpReq.Header.Set("Authorization", "[REDACTED]")
	}

	// false == headers only. See the doc comment above before changing this.
	requestDump, err := httputil.DumpRequestOut(dumpReq, false)
	if err != nil {
		return ""
	}

	// Still applied: a secret can appear in a non-Authorization header, and the
	// call is cheap. It is no longer the only thing standing between a user's
	// credential and the debug log.
	return RedactSecretFields(string(requestDump))
}

// secretBodyFields matches a JSON field whose value is a secret. RedactedReqInfo
// no longer dumps request bodies, so this is now defence in depth rather than
// the primary control -- it still scrubs anything secret-shaped that appears in
// a header, and it is exported for callers that log other API text.
var secretBodyFields = regexp.MustCompile(
	`(?i)"(apiToken|password|passwd|secret|privateKey|clientSecret|refreshToken|accessToken|token)"\s*:\s*"[^"]*"`)

// RedactSecretFields replaces the value of every known secret-bearing JSON
// field in s. It is deliberately keyed on field names rather than on the value
// looking secret: a redactor that has to recognise a secret will one day fail
// to, and this one only has to recognise the handful of names the API uses.
func RedactSecretFields(s string) string {
	return secretBodyFields.ReplaceAllString(s, `"$1": "[REDACTED]"`)
}

// TODO: I believe we want to delete this function as there is SetURLToConfig function
// But it is used in cmd/templates/setup/model.go.
func SaveURLToConfig(newURL string) error {
	newURL, err := userBaseURL(newURL)
	if err != nil {
		return err
	}

	if err = CreateConfigFileDirIfNotExists(); err != nil {
		return err
	}

	// Saves the URL to the config file with the path prefix
	// Or as an empty string, if that's needed
	if newURL == "" {
		setEndpoint("")

		// setEndpoint drops credentials only for an OAuth session whose
		// endpoint changed. An API key, or a session already at an empty
		// endpoint, would survive it, so clear explicitly: the token and any
		// OAuth session belong to the endpoint that was just reset.
		ClearCredentials()

		return UpdateConfigFile(append([]string{DataRobotURL, DataRobotAPIKey}, OAuthKeys...)...)
	}

	setEndpoint(newURL + DRAPIURLSuffix)

	return UpdateConfigFile(append([]string{DataRobotURL, DataRobotAPIKey}, OAuthKeys...)...)
}

// SetURLToConfig is a helper function that sets the DataRobot URL with the DRAPIURLSuffix in the config object.
// It is used by both cmd/auth/set-url and cmd/auth/login to ensure consistent URL formatting.
// It does NOT write to the config file, in order not to break drconfig.yaml file once URL is not valid or some issues with API key.
func SetURLToConfig(newURL string) error {
	newURL, err := userBaseURL(newURL)
	if err != nil {
		return err
	}

	setEndpoint(newURL + DRAPIURLSuffix)

	return nil
}

// setEndpoint sets the endpoint. An OAuth session, its access token included,
// belongs to the endpoint it signed in at, so a different endpoint drops it.
func setEndpoint(endpoint string) {
	if endpoint != viper.GetString(DataRobotURL) && IsOAuthSession() {
		ClearCredentials()
	}

	viper.Set(DataRobotURL, endpoint)
}

func urlFromShortcut(selectedOption string) string {
	selected := strings.TrimSpace(selectedOption)

	switch selected {
	case "":
		return ""
	case "1":
		return "https://app.datarobot.com"
	case "2":
		return "https://app.eu.datarobot.com"
	case "3":
		return "https://app.jp.datarobot.com"
	default:
		return selected
	}
}
