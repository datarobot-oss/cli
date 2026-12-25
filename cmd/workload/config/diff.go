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
	"strings"

	"github.com/datarobot/cli/cmd/workload/internal/idargs"
	"github.com/datarobot/cli/internal/fsutil"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/up"
	"github.com/datarobot/cli/internal/workload/wizard"
	"github.com/spf13/cobra"
)

// diffResult is the JSON shape of a --diff run. Each change reads from Against
// (have) to Path (want).
type diffResult struct {
	// Environment is the named environment compared, null for the default.
	Environment *string         `json:"environment"`
	Path        string          `json:"path"`
	Against     string          `json:"against"`
	Changes     []up.ChangeJSON `json:"changes"`
}

// checkDiffFlags refuses the flags that write or answer setup questions beside
// --diff, which would otherwise be ignored.
func checkDiffFlags(cmd *cobra.Command, f flags) error {
	if !cmd.Flags().Changed("diff") {
		return nil
	}

	if f.diff == "" {
		return errors.New("--diff needs an environment name or a manifest file")
	}

	var ignored []string

	for _, name := range append([]string{"sync-env", "copy-from", "spec-file", "skip-env"}, setupOnlyFlags...) {
		if cmd.Flags().Changed(name) {
			ignored = append(ignored, "--"+name)
		}
	}

	if len(ignored) > 0 {
		return fmt.Errorf("--diff only compares two manifests, so it cannot also apply %s", strings.Join(ignored, ", "))
	}

	return nil
}

// diffEnvironment prints how env's manifest differs from the one against names.
func diffEnvironment(cmd *cobra.Command, dir, env, against string, format outputformat.OutputFormat) error {
	path := manifest.PathFor(dir, env)
	if !fsutil.FileExists(path) {
		return fmt.Errorf("no %s in %s", manifest.FileNameFor(env), dir)
	}

	from, err := manifestSource("--diff", dir, against)
	if err != nil {
		return err
	}

	drift, err := up.CompareManifests(from, path)
	if err != nil {
		return err
	}

	if format == outputformat.OutputFormatJSON {
		return outputformat.PrintJSONEnvelope(cmd.OutOrStdout(), "diff", diffResult{
			Environment: idargs.EnvName(env),
			Path:        path,
			Against:     from,
			Changes:     drift.Changes(),
		})
	}

	// Nothing on stdout when they agree, so a script can test for empty output.
	if drift.Empty() {
		fmt.Fprintf(cmd.ErrOrStderr(), "No differences between %s and %s (workloadId and credential ids are not compared).\n",
			wizard.ShortPath(from), wizard.ShortPath(path))

		return nil
	}

	fmt.Fprintf(cmd.OutOrStdout(), "--- %s\n+++ %s\n", wizard.ShortPath(from), wizard.ShortPath(path))

	return drift.Render(cmd.OutOrStdout())
}
