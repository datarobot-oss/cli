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

// Package siteconfig reads the install-root /config route, the web UI's
// bootstrap document. The route is public and unversioned and sits outside
// /api/v2, so this package sends no credentials: it does not import
// internal/drapi, which owns the bearer token.
package siteconfig

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/charmbracelet/log"
	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/sanitize"
)

const (
	// route is the path of the bootstrap document at the install's root.
	route = "/config"

	// timeout bounds the read, so an install that hangs does not hold a caller back.
	timeout = 15 * time.Second

	// maxBodyBytes is the most a response may hold. The document is a few
	// kilobytes of UI constants.
	maxBodyBytes = 1 << 20

	// errorBodyBytes is how much of a refusal's body the error keeps.
	errorBodyBytes = 512

	// maxRedirects is the number of redirects one read follows, as net/http does
	// by default.
	maxRedirects = 10
)

// Config is the part of the document the CLI reads. The route is UI-shaped and
// unversioned, so a key it lacks stays unset. Every string is cleaned for a
// terminal.
type Config struct {
	ReleaseVersion                 string `json:"RELEASE_VERSION"`
	ExternalWebServerURL           string `json:"EXTERNAL_WEB_SERVER_URL"`
	IsEnterprise                   *bool  `json:"IS_ENTERPRISE"`
	CustomAppDefaultResourceBundle string `json:"CUSTOM_APP_DEFAULT_RESOURCE_BUNDLE"`
}

// StatusError is a refusal: the install answered with a status outside 2xx.
// Body is the start of the response.
type StatusError struct {
	StatusCode int
	URL        string
	Body       string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("HTTP %d from %s", e.StatusCode, e.URL)
}

// Read fetches the document from the configured install. A failure that never
// left the machine, such as an empty endpoint, is a plain error. A refusal is
// a *StatusError. Any other failure to get a usable answer (the install is
// unreachable, a redirect left the install, the answer is not JSON, or it is
// too large) is an error that says which.
func Read(ctx context.Context) (Config, error) {
	var cfg Config

	target, err := config.GetEndpointURL(route)
	if err != nil {
		return cfg, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return cfg, err
	}

	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", config.GetUserAgentHeader())

	log.Debug("Request Info: \n" + config.RedactedReqInfo(req))

	// The client takes http.DefaultTransport, where the CLI applies its TLS
	// settings (internal/tls), so a private CA reaches this read too.
	client := &http.Client{Timeout: timeout, CheckRedirect: stayOnOrigin}

	resp, err := client.Do(req)
	if err != nil {
		return cfg, err
	}

	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyBytes))

		return cfg, &StatusError{StatusCode: resp.StatusCode, URL: target, Body: string(raw)}
	}

	// A key of the wrong type fails the decode but leaves the others filled, so
	// the strings are cleaned whether or not it failed.
	err = decode(resp.Body, &cfg)

	cfg.ReleaseVersion = sanitize.Clean(cfg.ReleaseVersion)
	cfg.ExternalWebServerURL = sanitize.Clean(cfg.ExternalWebServerURL)
	cfg.CustomAppDefaultResourceBundle = sanitize.Clean(cfg.CustomAppDefaultResourceBundle)

	return cfg, err
}

// decode reads one JSON value from r into out. A response larger than
// maxBodyBytes is refused before it is decoded.
func decode(r io.Reader, out *Config) error {
	raw, err := io.ReadAll(io.LimitReader(r, maxBodyBytes+1))
	if err != nil {
		return err
	}

	if len(raw) > maxBodyBytes {
		return fmt.Errorf("the response is larger than %d MiB", maxBodyBytes>>20)
	}

	err = json.NewDecoder(bytes.NewReader(raw)).Decode(out)
	if err == nil {
		return nil
	}

	var syntax *json.SyntaxError

	if errors.As(err, &syntax) || errors.Is(err, io.EOF) {
		return fmt.Errorf("the response is not JSON (a login or proxy page?): %w", err)
	}

	return err
}

// stayOnOrigin refuses a redirect to another scheme, host or port than the
// request began on, so the read cannot be sent to a listener the install did
// not name.
func stayOnOrigin(req *http.Request, via []*http.Request) error {
	if len(via) >= maxRedirects {
		return errors.New("stopped after too many redirects")
	}

	first := via[0].URL
	if req.URL.Scheme != first.Scheme || req.URL.Host != first.Host {
		return fmt.Errorf("the install redirected to %s://%s, which is not the configured address; set the endpoint to it",
			req.URL.Scheme, req.URL.Host)
	}

	return nil
}
