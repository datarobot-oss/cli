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

package up

import (
	"bufio"
	"cmp"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/fsutil"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/up"
	"github.com/spf13/cobra"
)

// askMissing is the prompt for a workloadId the install does not have, nil when
// nobody can answer so the deploy recreates the workload. The question goes to
// stderr and the answer comes from the run's one stdin reader. Anything but a
// clear choice cancels.
func askMissing(cmd *cobra.Command, nonInteractive bool, stdin *bufio.Reader) func(string, string) (up.MissingChoice, string) {
	if nonInteractive || !canAskFn(cmd) {
		return nil
	}

	return func(workloadID, path string) (up.MissingChoice, string) {
		w := cmd.ErrOrStderr()
		file := filepath.Base(path)

		fmt.Fprintf(w, "\n%s names workload %s, which is not found on %s.\n"+
			"  1) Create a new environment file from it; %s stays as it is\n"+
			"  2) Replace the binding: deploy a new workload and write its ID into %s\n"+
			"  3) Cancel\n"+
			"? Choose [1-3] (default 3): ", file, workloadID, config.GetBaseURL(), file, file)

		choice, _ := readLine(stdin)

		switch choice {
		case "1":
			if env := askEnvName(cmd, stdin, filepath.Dir(path)); env != "" {
				return up.MissingNewEnv, env
			}
		case "2":
			return up.MissingReplace, ""
		}

		return up.MissingCancel, ""
	}
}

// askEnvName asks for the new environment's name. An empty line takes the
// suggestion, and the result is "" when there is none or the line was not
// entered.
func askEnvName(cmd *cobra.Command, stdin *bufio.Reader, dir string) string {
	suggested := suggestEnvName(dir)

	hint := "empty cancels"
	if suggested != "" {
		hint = "default " + suggested
	}

	fmt.Fprintf(cmd.ErrOrStderr(), "? Environment name (%s): ", hint)

	name, ok := readLine(stdin)
	if !ok {
		return ""
	}

	return cmp.Or(name, suggested)
}

// suggestEnvName is the active profile's name, "" when there is no profile, it
// cannot name an environment, or dir already has a file for it.
func suggestEnvName(dir string) string {
	name := config.ActiveProfile()
	if manifest.ValidateEnv(name) != nil || fsutil.FileExists(manifest.PathFor(dir, name)) {
		return ""
	}

	return name
}

// readLine returns the next line without its surrounding space. ok is false, and
// the line is "", unless Enter ended it: text followed by Ctrl-D is no answer.
func readLine(stdin *bufio.Reader) (string, bool) {
	line, err := stdin.ReadString('\n')
	if err != nil {
		return "", false
	}

	return strings.TrimSpace(line), true
}
