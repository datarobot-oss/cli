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

package dotenv

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDropRejectedDotenvToken(t *testing.T) {
	tests := []struct {
		name      string
		envToken  string
		fileToken string
		status    int
		dropped   bool
	}{
		{"rejected token from .env is dropped", "expired", "expired", http.StatusUnauthorized, true},
		{"rejected token not from .env is kept", "exported", "expired", http.StatusUnauthorized, false},
		{"valid token from .env is kept", "valid", "valid", http.StatusOK, false},
		{"server error keeps the token", "expired", "expired", http.StatusInternalServerError, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
			}))
			defer server.Close()

			repoDir := setupTestRepo(t)
			dotenv := "DATAROBOT_ENDPOINT=" + server.URL + "\nDATAROBOT_API_TOKEN=" + tt.fileToken + "\n"

			require.NoError(t, os.WriteFile(filepath.Join(repoDir, ".env"), []byte(dotenv), 0o600))
			t.Chdir(repoDir)
			t.Setenv("DATAROBOT_ENDPOINT", server.URL)
			t.Setenv("DATAROBOT_API_TOKEN", tt.envToken)

			dropRejectedDotenvToken(t.Context())

			token, set := os.LookupEnv("DATAROBOT_API_TOKEN")

			assert.Equal(t, tt.dropped, !set)

			if !tt.dropped {
				assert.Equal(t, tt.envToken, token)
			}
		})
	}
}
