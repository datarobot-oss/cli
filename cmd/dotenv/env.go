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
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/datarobot/cli/internal/fsutil"
)

// dotenvPath is the env file an environment uses: .env for the default, and
// .env.<env> otherwise. A read falls back to .env when .env.<env> does not
// exist, so one shared file keeps working for every environment. A write
// seeds .env.<env> from .env the first time, so the values carry over and the
// shared file is never modified by an environment's edit.
func dotenvPath(root, env string, forWrite bool) (string, error) {
	shared := filepath.Join(root, ".env")
	if env == "" {
		return shared, nil
	}

	named := filepath.Join(root, ".env."+env)
	if fsutil.FileExists(named) {
		return named, nil
	}

	if !fsutil.FileExists(shared) {
		return named, nil
	}

	if !forWrite {
		return shared, nil
	}

	data, err := os.ReadFile(shared)
	if err != nil {
		return "", fmt.Errorf("cannot read %s to seed %s: %w", shared, named, err)
	}

	info, err := os.Stat(shared)
	if err != nil {
		return "", fmt.Errorf("cannot read %s to seed %s: %w", shared, named, err)
	}

	if err := fsutil.AtomicWriteFile(named, data); err != nil {
		return "", fmt.Errorf("cannot create %s: %w", named, err)
	}

	// AtomicWriteFile gives a new file the default mode, and .env may be tighter.
	if err := os.Chmod(named, info.Mode().Perm()); err != nil {
		return "", fmt.Errorf("cannot set the mode of %s: %w", named, err)
	}

	return named, nil
}

// dotenvPathForEdit is dotenvPath for a write that can end without saving, such
// as an editor that is closed. When the call seeds .env.<env>, the returned
// function removes the copy again if it is still unchanged, so quitting leaves
// no snapshot that would stop later reads from following .env.
func dotenvPathForEdit(root, env string) (string, func(), error) {
	named := filepath.Join(root, ".env."+env)
	seeding := env != "" && !fsutil.FileExists(named)

	path, err := dotenvPath(root, env, true)
	if err != nil {
		return "", nil, err
	}

	if !seeding {
		return path, func() {}, nil
	}

	if seed, err := os.ReadFile(path); err == nil {
		return path, func() { removeIfUnchanged(path, seed) }, nil
	}

	return path, func() {}, nil
}

func removeIfUnchanged(path string, seed []byte) {
	if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, seed) {
		_ = os.Remove(path)
	}
}
