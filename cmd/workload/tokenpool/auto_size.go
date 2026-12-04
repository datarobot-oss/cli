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
	"fmt"
	"strings"
	"time"

	"github.com/datarobot/cli/cmd/internal/pollflags"
	"github.com/datarobot/cli/cmd/workload/internal/idargs"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/datarobot/cli/internal/workload"
	"github.com/spf13/cobra"
)

// A benchmark run takes minutes, so the wait polls gently and gives up after
// a quarter of an hour.
const (
	autoSizeInterval = 10 * time.Second
	autoSizeTimeout  = 15 * time.Minute
)

func autoSizeCmd() *cobra.Command {
	var poll pollflags.Set

	cmd := leaf{
		use:   "auto-size [<workload-id>]",
		short: "Size a workload's token pool by measuring the workload.",
		long: `Ask the workload's cluster to measure the workload with a benchmark and
set the token pool's size from the result. The run happens on the cluster;
the command only starts it and prints the pool as it is then. With --wait,
it reads the pool until the size comes from the measurement, then prints it.

` + accessHelp + `

` + idargs.HelpText + `

Example:
  dr workload token-pool auto-size
  dr workload token-pool auto-size 68b0c1d2e3f4a5b6c7d8e9f0 --wait`,
		args: cobra.MaximumNArgs(1),
		run: func(cmd *cobra.Command, ref idargs.Ref, _ []string, format outputformat.OutputFormat) error {
			// Read the calibration the pool has now, so a wait cannot finish on
			// the result of an earlier run.
			before := ""

			if poll.Wait {
				current, err := workload.GetTokenPool(ref.ID)
				if err != nil {
					return explain(ref, err, thePool, true)
				}

				before = calibrationID(current)
			}

			pool, err := workload.AutoSizeTokenPool(ref.ID)
			if err != nil {
				return explain(ref, err, thePool, true)
			}

			if !poll.Wait {
				if err := renderPool(cmd.OutOrStdout(), format, pool); err != nil || format == outputformat.OutputFormatJSON {
					return err
				}

				fmt.Fprintln(cmd.OutOrStdout(), "Sizing has started on the workload's cluster. "+
					"Run 'dr workload token-pool get' to follow it, or pass --wait.")

				return nil
			}

			pool, err = workload.WaitForTokenPool(cmd.Context(), ref.ID, poll.Interval, poll.Timeout,
				func(p *workload.TokenPool) bool { return sizingFailed(p) || sizedByCalibration(p, before) })

			switch {
			case err != nil:
				err = fmt.Errorf("sizing did not finish (%s): %w", describeSizing(pool), err)
			case sizingFailed(pool):
				err = fmt.Errorf("sizing failed (%s)", describeSizing(pool))
			}

			return showPool(cmd, ref, format, pool, err, false)
		},
	}.command()

	pollflags.RegisterWithDefaults(cmd, &poll, autoSizeInterval, autoSizeTimeout,
		"Wait until the pool's size comes from the measurement.")

	return cmd
}

// The server's contract for an auto-size in progress is proposed, not final.
// The functions below are the one place to change when it settles.

// sizedByCalibration is when an auto-size has finished: the pool says its
// size came from a calibration other than the one it had before the run, and
// its phase is no longer a pending one. A pool whose cluster reports no phase
// yet is still waiting. Without calibration ids there is nothing to compare,
// so the source and phase decide alone.
func sizedByCalibration(pool *workload.TokenPool, before string) bool {
	if pool.Sizing == nil || pool.Sizing.Source != "calibration" {
		return false
	}

	if id := calibrationID(pool); id != "" && id == before {
		return false
	}

	switch phase(pool) {
	case "", "pending", "calibrating":
		return false
	default:
		return true
	}
}

// sizingFailed is when the cluster gave up on the run.
func sizingFailed(pool *workload.TokenPool) bool {
	switch phase(pool) {
	case "failed", "error":
		return true
	default:
		return false
	}
}

func phase(pool *workload.TokenPool) string {
	if pool == nil || pool.Status == nil || pool.Status.Phase == nil {
		return ""
	}

	return strings.ToLower(*pool.Status.Phase)
}

func calibrationID(pool *workload.TokenPool) string {
	if pool == nil || pool.Sizing == nil || pool.Sizing.CalibrationID == nil {
		return ""
	}

	return *pool.Sizing.CalibrationID
}

// describeSizing says where the pool stood when the wait ended.
func describeSizing(pool *workload.TokenPool) string {
	if pool == nil {
		return "pool not read"
	}

	source := "unknown"
	if pool.Sizing != nil {
		source = pool.Sizing.Source
	}

	return fmt.Sprintf("sizing source %q, phase %q", source, phase(pool))
}
