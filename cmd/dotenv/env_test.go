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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDotenvPath(t *testing.T) {
	t.Run("default environment is .env", func(t *testing.T) {
		dir := t.TempDir()

		got, err := dotenvPath(dir, "", true)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, ".env"), got)
		assert.NoFileExists(t, got, "resolving never creates the default file")
	})

	t.Run("a read falls back to the shared file and creates nothing", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1\n"), 0o600))

		got, err := dotenvPath(dir, "prod", false)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, ".env"), got)
		assert.NoFileExists(t, filepath.Join(dir, ".env.prod"))
	})

	t.Run("a write seeds the named file and leaves the shared one alone", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1\n"), 0o600))

		got, err := dotenvPath(dir, "prod", true)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, ".env.prod"), got)

		seeded, err := os.ReadFile(got)
		require.NoError(t, err)
		assert.Equal(t, "A=1\n", string(seeded))

		require.NoError(t, os.WriteFile(got, []byte("A=2\n"), 0o600))

		shared, err := os.ReadFile(filepath.Join(dir, ".env"))
		require.NoError(t, err)
		assert.Equal(t, "A=1\n", string(shared))

		again, err := dotenvPath(dir, "prod", true)
		require.NoError(t, err)

		kept, err := os.ReadFile(again)
		require.NoError(t, err)
		assert.Equal(t, "A=2\n", string(kept), "an existing named file is never re-seeded")
	})

	t.Run("the named file wins over the shared one", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env"), []byte("A=1\n"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".env.qa"), []byte("A=9\n"), 0o600))

		got, err := dotenvPath(dir, "qa", false)
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(dir, ".env.qa"), got)
	})
}
