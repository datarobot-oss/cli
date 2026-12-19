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

package del

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/datarobot/cli/internal/workload/wapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Purging one environment must leave the others' state alone, in both
// directions: a named purge keeps the default, and a default purge keeps the
// named ones.
func TestPurgeStateIsScopedToOneEnvironment(t *testing.T) {
	setup := func(t *testing.T) string {
		t.Helper()

		dir := t.TempDir()

		for _, env := range []string{"", "staging", "prod"} {
			stateDir := wapi.Target{Dir: dir, Env: env}.StateDir()
			require.NoError(t, os.MkdirAll(stateDir, 0o750))
			require.NoError(t, os.WriteFile(filepath.Join(stateDir, "config.json"), []byte("{}"), 0o600))
		}

		return dir
	}

	t.Run("a named purge keeps the default and the others", func(t *testing.T) {
		dir := setup(t)

		purgeState(wapi.Target{Dir: dir, Env: "staging"}, &purgeReport{})

		assert.NoDirExists(t, wapi.Target{Dir: dir, Env: "staging"}.StateDir())
		assert.FileExists(t, filepath.Join(wapi.Target{Dir: dir, Env: ""}.StateDir(), "config.json"))
		assert.FileExists(t, filepath.Join(wapi.Target{Dir: dir, Env: "prod"}.StateDir(), "config.json"))
	})

	t.Run("a default purge keeps the named environments", func(t *testing.T) {
		dir := setup(t)

		purgeState(wapi.Target{Dir: dir}, &purgeReport{})

		assert.NoFileExists(t, filepath.Join(wapi.Target{Dir: dir, Env: ""}.StateDir(), "config.json"))
		assert.FileExists(t, filepath.Join(wapi.Target{Dir: dir, Env: "staging"}.StateDir(), "config.json"))
		assert.FileExists(t, filepath.Join(wapi.Target{Dir: dir, Env: "prod"}.StateDir(), "config.json"))
	})
}
