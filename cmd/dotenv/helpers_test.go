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

	"github.com/datarobot/cli/internal/cli"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDropRejectedDotenvToken(t *testing.T) {
	tests := []struct {
		name         string
		envToken     string
		fileToken    string
		fileEndpoint string // empty: the test server's
		output       bool   // .env in setup's --output folder, not the repository root
		status       int
		dropped      bool
		failed       bool // reported here, so the stored login is not tried
	}{
		{"rejected token from .env is dropped", "expired", "expired", "", false, http.StatusUnauthorized, true, false},
		{"rejected token from --output .env is dropped", "expired", "expired", "", true, http.StatusUnauthorized, true, false},
		{"rejected token not from .env is kept", "exported", "expired", "", false, http.StatusUnauthorized, false, false},
		{"token for another endpoint is kept", "expired", "expired", "https://other.example/api/v2", false, http.StatusUnauthorized, false, false},
		{"valid token from .env is kept", "valid", "valid", "", false, http.StatusOK, false, false},
		{"server error keeps the token", "expired", "expired", "", false, http.StatusInternalServerError, false, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.status)
			}))
			defer server.Close()

			fileEndpoint := tt.fileEndpoint
			if fileEndpoint == "" {
				fileEndpoint = server.URL
			}

			repoDir := setupTestRepo(t)
			envDir := repoDir

			cmd := &cobra.Command{}
			cmd.Flags().String("output", "", "")
			cmd.SetContext(t.Context())

			if tt.output {
				envDir = t.TempDir()

				require.NoError(t, cmd.Flags().Set("output", envDir))
			}

			dotenv := "DATAROBOT_ENDPOINT=" + fileEndpoint + "\nDATAROBOT_API_TOKEN=" + tt.fileToken + "\n"

			require.NoError(t, os.WriteFile(filepath.Join(envDir, ".env"), []byte(dotenv), 0o600))
			t.Chdir(repoDir)
			t.Setenv("DATAROBOT_ENDPOINT", server.URL)
			t.Setenv("DATAROBOT_API_TOKEN", tt.envToken)

			err := dropRejectedDotenvToken(cmd)
			if tt.failed {
				require.ErrorIs(t, err, cli.ErrSilent)
			} else {
				require.NoError(t, err)
			}

			token, set := os.LookupEnv("DATAROBOT_API_TOKEN")

			assert.Equal(t, tt.dropped, !set)

			if !tt.dropped {
				assert.Equal(t, tt.envToken, token)
			}
		})
	}
}
