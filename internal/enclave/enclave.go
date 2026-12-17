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

// Package enclave talks to the public Enclaves API at /api/v2/enclaves.
//
// Both halves of that path are new in CMPT-7347 (covalent-cloud-server#681,
// merged 2026-09-04, so the first release after v11.12.0). The API used to sit
// behind a /covalent ingress prefix, and its RBAC and lifecycle routes used to
// answer under /outposts; it is now registered at the canonical DataRobot path,
// so a single base path covers the whole surface.
//
// The old spellings still answer server-side as deprecated aliases, but this
// package uses only the new ones -- against a Covalent older than that change
// every enclave command 404s.
package enclave

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/drapi"
)

// Enclave statuses as serialized by the server (EnclaveStatus StrEnum). CREATED
// is a transient pre-registration state the public API never returns on its own.
const (
	StatusCreated    = "CREATED"
	StatusRegistered = "REGISTERED"
	StatusActive     = "ACTIVE"
	StatusDrain      = "DRAIN"
	StatusDown       = "DOWN"
	StatusMaint      = "MAINT"
)

// basePath is the collection route, and the prefix every sub-resource hangs off.
// There is no trailing slash; requests must match the route exactly to avoid a
// 307 redirect.
const basePath = "/api/v2/enclaves"

// Enclave is the projection of an enclave record returned by GET /enclaves and
// GET /enclaves/{id}. Those responses are serialized snake_case (no alias
// generator on the server schema), hence the dispatch_url tag.
type Enclave struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DispatchURL string `json:"dispatch_url"`
	Status      string `json:"status"`
}

// UnmarshalJSON also reads dispatchUrl: a Workload API that serves the Enclaves
// API itself answers camelCase.
func (e *Enclave) UnmarshalJSON(data []byte) error {
	type snakeCase Enclave

	var wire struct {
		snakeCase

		DispatchURL string `json:"dispatchUrl"`
	}

	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}

	*e = Enclave(wire.snakeCase)

	if e.DispatchURL == "" {
		e.DispatchURL = wire.DispatchURL
	}

	return nil
}

// InstallationSecret is one K8s Secret's literal contents the installer must
// materialize on the enclave cluster. Returned only by register and never
// persisted server-side, so the register command output is the sole place it
// ever appears.
type InstallationSecret struct {
	Data map[string]string `json:"data"`
}

// RegistrationResult is the POST /enclaves response. Unlike the GET schema it
// is serialized camelCase (the server schema sets explicit aliases).
type RegistrationResult struct {
	EnclaveID           string                        `json:"enclaveId"`
	Name                string                        `json:"name"`
	Status              string                        `json:"status"`
	InstallationSecrets map[string]InstallationSecret `json:"installationSecrets"`
}

type registerRequest struct {
	Name   string            `json:"name"`
	Labels map[string]string `json:"labels,omitempty"`
}

// escapeID percent-encodes a user-supplied enclave id so it always stays a
// single URL path segment.
func escapeID(id string) string {
	return url.PathEscape(id)
}

// RegisterEnclave registers a new enclave and returns the created record
// together with its one-shot installation secrets. The server replies 201 with
// the full registration document inline. A name already registered for the
// tenant yields a 409.
func RegisterEnclave(name string, labels map[string]string) (*RegistrationResult, error) {
	url, err := config.GetEndpointURL(basePath)
	if err != nil {
		return nil, err
	}

	var result RegistrationResult

	if err := drapi.PostJSON(url, "enclave", registerRequest{Name: name, Labels: labels}, &result); err != nil {
		return nil, err
	}

	return &result, nil
}

// GetEnclave fetches a single enclave by id.
func GetEnclave(enclaveID string) (*Enclave, error) {
	url, err := config.GetEndpointURL(basePath + "/" + escapeID(enclaveID))
	if err != nil {
		return nil, err
	}

	var enclave Enclave

	if err := drapi.GetJSON(url, "enclave", &enclave); err != nil {
		return nil, err
	}

	return &enclave, nil
}

// enclavePage is one page of the list where the server paginates it.
type enclavePage struct {
	TotalCount int       `json:"totalCount"`
	Data       []Enclave `json:"data"`
}

// ListEnclaves returns every enclave visible to the caller. The endpoint
// responds with a bare JSON array, or, on a Workload API that serves the
// Enclaves API itself, with pages that are read to the end.
func ListEnclaves() ([]Enclave, error) {
	url, err := config.GetEndpointURL(basePath)
	if err != nil {
		return nil, err
	}

	var body json.RawMessage

	if err := drapi.GetJSON(url, "enclaves", &body); err != nil {
		return nil, err
	}

	var enclaves []Enclave

	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
		if err := json.Unmarshal(body, &enclaves); err != nil {
			return nil, err
		}

		return enclaves, nil
	}

	var page enclavePage

	if err := json.Unmarshal(body, &page); err != nil {
		return nil, err
	}

	enclaves = page.Data

	for len(page.Data) > 0 && len(enclaves) < page.TotalCount {
		page = enclavePage{}

		if err := drapi.GetJSON(url+"?offset="+strconv.Itoa(len(enclaves)), "enclaves", &page); err != nil {
			return nil, err
		}

		enclaves = append(enclaves, page.Data...)
	}

	return enclaves, nil
}

// DeactivateEnclave marks an enclave inactive and returns the updated record.
// The endpoint takes no request body and replies 200 with the enclave.
func DeactivateEnclave(enclaveID string) (*Enclave, error) {
	url, err := config.GetEndpointURL(basePath + "/" + escapeID(enclaveID) + "/deactivate")
	if err != nil {
		return nil, err
	}

	var enclave Enclave

	// No body param server-side; send an empty object so the request carries
	// valid JSON matching the application/json content type.
	if err := drapi.PostJSON(url, "enclave", struct{}{}, &enclave); err != nil {
		return nil, err
	}

	return &enclave, nil
}

// ReactivateEnclave returns a manually deactivated enclave to service and
// returns the updated record. Like deactivate, the endpoint takes no request
// body and replies 200 with the enclave.
func ReactivateEnclave(enclaveID string) (*Enclave, error) {
	url, err := config.GetEndpointURL(basePath + "/" + escapeID(enclaveID) + "/reactivate")
	if err != nil {
		return nil, err
	}

	var enclave Enclave

	if err := drapi.PostJSON(url, "enclave", struct{}{}, &enclave); err != nil {
		return nil, err
	}

	return &enclave, nil
}

// DeleteEnclave deletes an enclave. The server replies 204 on success and 404
// when no enclave with the id exists.
func DeleteEnclave(enclaveID string) error {
	url, err := config.GetEndpointURL(basePath + "/" + escapeID(enclaveID))
	if err != nil {
		return err
	}

	return drapi.DeleteJSON(url, "enclave", nil, nil)
}

// ParseLabels turns repeated key=value flag values into a labels map, rejecting
// malformed entries and empty keys.
func ParseLabels(values []string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}

	labels := make(map[string]string, len(values))

	for _, v := range values {
		key, value, found := strings.Cut(v, "=")
		if !found || key == "" {
			return nil, fmt.Errorf("invalid label %q: expected key=value", v)
		}

		labels[key] = value
	}

	return labels, nil
}
