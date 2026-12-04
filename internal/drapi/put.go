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
	"bytes"
	"encoding/json"
	"net/http"
	"time"

	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/log"
)

// Put sends body as JSON via HTTP PUT, which replaces the resource as a whole.
// timeout optionally overrides DefaultClientTimeout, as it does for Patch, and
// a failure carries the server's error body, as Patch's does.
func Put(url, info string, body any, timeout ...time.Duration) (*http.Response, error) {
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequest(http.MethodPut, url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")

	if err := AuthorizeRequest(req); err != nil {
		return nil, err
	}

	log.Debugf("Replacing %s at: %s", info, url)
	log.Debug("Request Info: \n" + config.RedactedReqInfo(req))

	var t time.Duration
	if len(timeout) > 0 {
		t = timeout[0]
	}

	resp, err := Do(req, t)
	if err != nil {
		return nil, err
	}

	// A PUT that creates answers 201, one that replaces 200 or 204.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		return nil, ErrFromResp(resp, url)
	}

	return resp, nil
}

// PutJSON is Put with the response body decoded into v. A 204, or a nil v,
// decodes nothing.
func PutJSON(url, info string, body, v any, timeout ...time.Duration) error {
	resp, err := Put(url, info, body, timeout...)
	if err != nil {
		return err
	}

	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNoContent || v == nil {
		return nil
	}

	return json.NewDecoder(resp.Body).Decode(v)
}
