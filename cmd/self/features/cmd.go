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

package selffeatures

import (
	"fmt"

	"github.com/datarobot/cli/internal/features"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/datarobot/cli/tui"
	"github.com/spf13/cobra"
)

const (
	statusEnabled  = "enabled"
	statusDisabled = "disabled"
)

// GateOutput is one active gate as reported by `dr self features`.
type GateOutput struct {
	Name        string `json:"name"`
	Stage       string `json:"stage"`
	Since       string `json:"since"`
	Enabled     bool   `json:"enabled"`
	EnvVar      string `json:"envVar"`
	Description string `json:"description"`
	DocsURL     string `json:"docsUrl,omitempty"`
}

// GraduatedOutput is one tombstoned gate as reported by `dr self features`.
type GraduatedOutput struct {
	Name        string `json:"name"`
	GraduatedIn string `json:"graduatedIn"`
	Note        string `json:"note,omitempty"`
}

func Cmd() *cobra.Command {
	var outputFormat outputformat.OutputFormat

	cmd := &cobra.Command{
		Use:   "features",
		Short: "🧩 List feature gates and whether they are enabled",
		Long: "List the CLI's feature gates: each gate's stage, the release it shipped in, " +
			"whether it is enabled, and the environment variable that enables it. " +
			"Gates that have graduated (and whose variables are no longer needed) are listed separately.",
		Args: cobra.NoArgs,
		RunE: run,
	}

	outputformat.AddFlag(cmd, &outputFormat)

	return cmd
}

func run(cmd *cobra.Command, _ []string) error {
	gates := gateOutputs()
	graduated := graduatedOutputs()

	if outputformat.GetFormat(cmd) == outputformat.OutputFormatJSON {
		return outputformat.PrintJSONEnvelopeWithMeta(cmd.OutOrStdout(), "gates", gates,
			map[string]any{"graduated": graduated})
	}

	out := cmd.OutOrStdout()

	_, err := fmt.Fprint(out, render(gates, graduated, tui.TerminalWidth(out)))

	return err
}

func gateOutputs() []GateOutput {
	all := features.AllGates()
	out := make([]GateOutput, 0, len(all))

	for _, g := range all {
		out = append(out, GateOutput{
			Name:        g.Name,
			Stage:       string(g.Stage),
			Since:       g.Since,
			Enabled:     features.Enabled(g.Name),
			EnvVar:      features.EnvVarName(g.Name),
			Description: g.Description,
			DocsURL:     g.DocsURL,
		})
	}

	return out
}

func graduatedOutputs() []GraduatedOutput {
	all := features.AllTombstones()
	out := make([]GraduatedOutput, 0, len(all))

	for _, t := range all {
		out = append(out, GraduatedOutput{
			Name:        t.Name,
			GraduatedIn: t.GraduatedIn,
			Note:        t.Note,
		})
	}

	return out
}
