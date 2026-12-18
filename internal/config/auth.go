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
	"net/url"
	"time"

	"github.com/datarobot/cli/internal/log"
	"github.com/spf13/viper"
)

type contextKey string

const userAgentKey contextKey = "userAgent"

// WithUserAgent adds a custom User-Agent to the context.
func WithUserAgent(ctx context.Context, userAgent string) context.Context {
	return context.WithValue(ctx, userAgentKey, userAgent)
}

func getUserAgent(ctx context.Context) string {
	if ua, ok := ctx.Value(userAgentKey).(string); ok && ua != "" {
		return ua
	}

	return GetUserAgentHeader()
}

// HTTPStatusError is a non-200 answer to the version check, so callers can tell
// a rejected token (401/403) from a server or endpoint problem.
type HTTPStatusError struct {
	StatusCode int
}

func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("token verification returned HTTP %d", e.StatusCode)
}

// VerifyToken verifies if the datarobot endpoint + api key pair correspond to a valid pair.
// A non-200 response is returned as *HTTPStatusError.
//
// An install that serves the Workload API without the rest of the DataRobot API
// has no /version/, and its 404 is no verdict on the token, so the Workload API
// is asked instead. When that is not there either, the 404 stands.
func VerifyToken(ctx context.Context, datarobotEndpoint, token string) error {
	_, err := url.Parse(datarobotEndpoint)
	if err != nil {
		return err
	}

	if token == "" {
		return errors.New("empty token")
	}

	status, err := tokenCheckStatus(ctx, datarobotEndpoint+"/version/", token)
	if err != nil {
		return err
	}

	if status == http.StatusNotFound {
		workloadAPIStatus, workloadAPIErr := tokenCheckStatus(ctx, datarobotEndpoint+"/workloads/?limit=1", token)
		if workloadAPIErr == nil && workloadAPIStatus != http.StatusNotFound {
			status = workloadAPIStatus
		}
	}

	if status != http.StatusOK {
		return &HTTPStatusError{StatusCode: status}
	}

	return nil
}

// tokenCheckStatus is the status a GET of checkURL answers the token with.
func tokenCheckStatus(ctx context.Context, checkURL, token string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checkURL, nil)
	if err != nil {
		return 0, err
	}

	bearer := "Bearer " + token
	req.Header.Add("Authorization", bearer)
	req.Header.Add("User-Agent", getUserAgent(ctx))

	if IsAPIConsumerTrackingEnabled() {
		req.Header.Add("X-DataRobot-Api-Consumer-Trace", "datarobot.cli.auth.verify")
	}

	log.Debug("Request Info: \n" + RedactedReqInfo(req))

	client := &http.Client{
		Timeout: 30 * time.Second,
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}

	defer resp.Body.Close()

	return resp.StatusCode, nil
}

// GetAPIKey returns the stored token if the server accepts it. An OAuth
// session's token is refreshed instead of verified (see oauthAccessToken).
func GetAPIKey(ctx context.Context) (string, error) {
	if IsOAuthSession() {
		return oauthAccessToken(ctx)
	}

	viperEndpoint := viper.GetString(DataRobotURL)
	viperToken := viper.GetString(DataRobotAPIKey)

	// Returns valid API key if there is one, otherwise returns an empty string
	err := VerifyToken(ctx, viperEndpoint, viperToken)
	if err != nil {
		return "", err
	}

	return viperToken, nil
}
