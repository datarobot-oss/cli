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
	"errors"
	"fmt"
	"path/filepath"

	"github.com/datarobot/cli/internal/fsutil"
	"github.com/datarobot/cli/internal/workload/manifest"
)

// defaultEnvName is what --copy-from calls the default environment, the file
// that has no environment in its name.
const defaultEnvName = "default"

// manifestSource resolves the value of flag: a path to a manifest, or the name
// of an environment in this project, with "default" for .datarobot.yaml.
func manifestSource(flag, dir, from string) (string, error) {
	if fsutil.FileExists(from) {
		return from, nil
	}

	env := from
	if from == defaultEnvName {
		env = ""
	}

	if err := manifest.ValidateEnv(env); err != nil {
		return "", fmt.Errorf("%s %q is neither a file nor a valid environment name: %w", flag, from, err)
	}

	path := manifest.PathFor(dir, env)
	if !fsutil.FileExists(path) {
		return "", fmt.Errorf("%s %q: no file of that name and no %s in %s", flag, from, manifest.FileNameFor(env), dir)
	}

	return path, nil
}

// createEnvironment writes the manifest of a new environment from an existing
// one, with no workload binding and unfinished credential references.
func createEnvironment(dir, env, from string) (string, error) {
	if env == "" {
		return "", errors.New("--copy-from creates an environment, so it needs --env <name>")
	}

	src, err := manifestSource("--copy-from", dir, from)
	if err != nil {
		return "", err
	}

	dst := manifest.PathFor(dir, env)

	if _, err := manifest.CopyEnvironment(src, dst); err != nil {
		return "", fmt.Errorf("cannot create %s from %s: %w", filepath.Base(dst), filepath.Base(src), err)
	}

	return dst, nil
}
