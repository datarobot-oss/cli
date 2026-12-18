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

package manifest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// envNamePattern keeps an environment name safe as a path segment and as a
// file-name component: lowercase because the sync ignore matcher folds the
// paths it is given, and no dots, separators or leading dash so it can never
// climb out of the project or read as a flag.
var envNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// ValidateEnv rejects an environment name that is not safe to use as a path
// segment. "" is valid and means the default environment; "default" is
// refused, because it is how --copy-from names that environment. Call it before
// anything on disk is touched.
func ValidateEnv(env string) error {
	if env == "default" {
		return errors.New(`environment name "default" is reserved for ` + FileName +
			`: omit --env and unset DATAROBOT_CLI_WORKLOAD_ENV to select it`)
	}

	if env == "" || envNamePattern.MatchString(env) {
		return nil
	}

	return fmt.Errorf(
		"invalid environment name %q: use 1 to 32 lowercase letters, digits, '-' or '_', starting with a letter or digit",
		env)
}

// FileNameFor is the manifest file name of an environment: FileName for the
// default environment ("") and .datarobot.<env>.yaml otherwise.
func FileNameFor(env string) string {
	if env == "" {
		return FileName
	}

	return ".datarobot." + env + ".yaml"
}

// EnvFlag is the " --env <name>" a remedy has to carry to reach an environment,
// and empty for the default one.
func EnvFlag(env string) string {
	if env == "" {
		return ""
	}

	return " --env " + env
}

// PathFor returns the manifest path of an environment in a project directory.
func PathFor(dir, env string) string {
	return filepath.Join(dir, FileNameFor(env))
}

// EnvOf recovers the environment a manifest path belongs to: "" for
// .datarobot.yaml and <env> for .datarobot.<env>.yaml. A path that is neither
// is the default environment.
func EnvOf(path string) string {
	name := filepath.Base(path)
	if name == FileName || !strings.HasPrefix(name, ".datarobot.") || !strings.HasSuffix(name, ".yaml") {
		return ""
	}

	return strings.TrimSuffix(strings.TrimPrefix(name, ".datarobot."), ".yaml")
}

// CopyEnvironment creates dst as a new environment's manifest from src: the
// same spec with no workload binding and every credential reference put back
// to the unfinished placeholder, so the next --sync-env mints credentials on
// the install the new environment targets. dst is never overwritten. It
// reports how many credential references it reset.
func CopyEnvironment(src, dst string) (int, error) {
	m, err := Load(src)
	if err != nil {
		return 0, err
	}

	compiled, err := m.Compile()
	if err != nil {
		return 0, err
	}

	ids := make(map[string]bool, len(compiled.CredentialRefs))
	for _, ref := range compiled.CredentialRefs {
		ids[ref.CredentialID] = true
	}

	rendered, reset, err := renderCopy(src, m.WorkloadID(), ids)
	if err != nil {
		return 0, err
	}

	if err := Write(dst, rendered); err != nil {
		return 0, err
	}

	return reset, nil
}

// renderCopy renders src with its binding cleared and its credential
// references reset, and reports how many it reset. Both edits are made before
// anything is written, so a refused edit leaves no copy that is still bound to
// the source's workload.
func renderCopy(src, workloadID string, ids map[string]bool) ([]byte, int, error) {
	reset := 0

	changed, rendered, err := renderEdit(src, "copy the environment", false, func(root *yaml.Node) (bool, error) {
		cleared := false

		if workloadID != "" {
			var err error

			if cleared, err = clearWorkloadID(root, workloadID); err != nil {
				return false, err
			}
		}

		reset = resetCredentialRefs(root, ids)

		return cleared || reset > 0, nil
	})
	if err != nil {
		return nil, 0, err
	}

	if !changed {
		rendered, err = os.ReadFile(src)
		if err != nil {
			return nil, 0, fmt.Errorf("cannot read manifest %s: %w", src, err)
		}
	}

	return rendered, reset, nil
}
