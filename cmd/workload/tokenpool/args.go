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

package tokenpool

import (
	"github.com/datarobot/cli/cmd/internal/pollflags"
	"github.com/datarobot/cli/cmd/workload/internal/idargs"
	"github.com/datarobot/cli/internal/auth"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/datarobot/cli/internal/telemetry"
	"github.com/spf13/cobra"
)

// leaf is what one token-pool leaf adds to the shape they all share: the
// optional workload id resolved, --dir, authentication, telemetry and
// --output-format, and for a change, --yes and the poll flags.
type leaf struct {
	use, short, long string
	// change marks a leaf that rolls the workload: it takes --yes and --wait.
	change bool
	// check runs before the workload is resolved, so a bad flag is refused
	// before a manifest is read and is not reported as a missing one.
	check func(cmd *cobra.Command) error
	run   func(cmd *cobra.Command, ref idargs.Ref, format outputformat.OutputFormat, poll pollflags.Set) error
}

func (l leaf) command() *cobra.Command {
	var (
		format outputformat.OutputFormat
		ref    idargs.Ref
		poll   pollflags.Set
	)

	cmd := &cobra.Command{
		Use:          l.use,
		Short:        l.short,
		Long:         l.long,
		Args:         cobra.MaximumNArgs(1),
		PreRunE:      auth.EnsureAuthenticatedE,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			format = outputformat.GetFormat(cmd)

			if l.check != nil {
				if err := l.check(cmd); err != nil {
					return err
				}
			}

			var err error

			if ref, err = idargs.Resolve(cmd, args); err != nil {
				return err
			}

			return l.run(cmd, ref, format, poll)
		},
	}

	outputformat.AddFlag(cmd, &format)
	idargs.AddDirFlag(cmd)

	if l.change {
		idargs.AddYesFlag(cmd, "Skip the confirmation before the change. The rolling restart is still announced.")
		pollflags.RegisterWithDefaults(cmd, &poll, settleInterval, settleTimeout,
			"Wait until the workload runs with the new token governance, then print it.")
	}

	telemetry.TrackWith(cmd, func(_ *cobra.Command, args []string) map[string]any {
		props := map[string]any{
			"workload_id":        idargs.TelemetryID(ref, args),
			"workload_id_source": ref.Source,
			"output_format":      string(format),
		}

		if l.change {
			props["wait"] = poll.Wait
		}

		return props
	})

	return cmd
}
