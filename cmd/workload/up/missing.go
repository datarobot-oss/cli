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
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/fsutil"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/up"
)

var nonNamePart = regexp.MustCompile(`[^a-z0-9]+`)

// suggestEnvName turns the install host into an environment name that no file
// in dir uses yet.
func suggestEnvName(dir, baseURL string) string {
	name := "other"

	if u, err := url.Parse(baseURL); err == nil && u.Hostname() != "" {
		name = strings.Trim(nonNamePart.ReplaceAllString(strings.ToLower(u.Hostname()), "-"), "-")
	}

	if len(name) > 28 {
		name = strings.Trim(name[:28], "-")
	}

	candidate := name

	for i := 2; fsutil.FileExists(manifest.PathFor(dir, candidate)); i++ {
		candidate = name + "-" + strconv.Itoa(i)
	}

	return candidate
}

// chooseMissing asks what to do about a workloadId this install does not have.
// The question goes to stderr and the answer comes from the run's one stdin
// reader. An answer that cannot be read, or an empty one, cancels: nothing is
// written on a guess.
func chooseMissing(w io.Writer, stdin *bufio.Reader, dir string) func(string, string) (up.MissingChoice, string, error) {
	return func(workloadID, file string) (up.MissingChoice, string, error) {
		fmt.Fprintf(w, "\n%s names workload %s, which is not on this install (%s).\n"+
			"  1) Create a new environment file from it; %s stays as it is\n"+
			"  2) Replace the binding: deploy a new workload here and write its ID into %s\n"+
			"  3) Cancel\n? Choose [1-3] (default 3): ", file, workloadID, config.GetBaseURL(), file, file)

		switch readLine(stdin) {
		case "1":
			suggested := suggestEnvName(dir, config.GetBaseURL())

			fmt.Fprintf(w, "? Environment name (default %s): ", suggested)

			name := readLine(stdin)
			if name == "" {
				name = suggested
			}

			return up.MissingNewEnv, name, nil
		case "2":
			return up.MissingReplace, "", nil
		default:
			return up.MissingCancel, "", nil
		}
	}
}

func readLine(stdin *bufio.Reader) string {
	line, _ := stdin.ReadString('\n')

	return strings.TrimSpace(line)
}
