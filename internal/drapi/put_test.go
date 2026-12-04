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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPutJSON_SendsTheBodyAndDecodesTheAnswer(t *testing.T) {
	defer resetTokenForTest(t, "test-token")()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPut, r.Method)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

		var body map[string]string

		assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		assert.Equal(t, map[string]string{"k": "v"}, body)

		_, _ = w.Write([]byte(`{"id":"xyz"}`))
	}))
	defer server.Close()

	var out struct {
		ID string `json:"id"`
	}

	require.NoError(t, PutJSON(server.URL, "", map[string]string{"k": "v"}, &out))
	assert.Equal(t, "xyz", out.ID)
}

// A PUT that creates the resource answers 201, which is a success too.
func TestPutJSON_201Created(t *testing.T) {
	defer resetTokenForTest(t, "test-token")()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"new"}`))
	}))
	defer server.Close()

	var out struct {
		ID string `json:"id"`
	}

	require.NoError(t, PutJSON(server.URL, "", map[string]string{}, &out))
	assert.Equal(t, "new", out.ID)
}

// 204 has no body: decoding it would surface io.EOF and mask a success.
func TestPutJSON_204NoContent(t *testing.T) {
	defer resetTokenForTest(t, "test-token")()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	var out struct {
		ID string `json:"id"`
	}

	require.NoError(t, PutJSON(server.URL, "", map[string]string{}, &out))
	assert.Empty(t, out.ID)
}

func TestPutJSON_ErrorCarriesBodyDetail(t *testing.T) {
	defer resetTokenForTest(t, "test-token")()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"detail":"objective is invalid"}`))
	}))
	defer server.Close()

	err := PutJSON(server.URL, "", map[string]string{}, nil)
	require.Error(t, err)

	var httpErr *HTTPError

	require.ErrorAs(t, err, &httpErr)
	assert.Equal(t, http.StatusUnprocessableEntity, httpErr.StatusCode)
	assert.Contains(t, err.Error(), "objective is invalid")
}
