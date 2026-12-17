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

// Package rollout asks before a settings change and follows the rolling
// replacement it starts, for the commands that change a workload's runtime.
package rollout

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/datarobot/cli/cmd/internal/pollflags"
	"github.com/datarobot/cli/cmd/workload/internal/idargs"
	"github.com/datarobot/cli/internal/workload"
	"github.com/spf13/cobra"
)

// WaitReplacementFunc is the shape of workload.WaitForReplacement.
type WaitReplacementFunc func(ctx context.Context, workloadID string, started *workload.Replacement,
	interval, timeout time.Duration, onTick func(*workload.Replacement)) (*workload.Replacement, error)

// WaitWorkloadFunc is the shape of workload.WaitForWorkload.
type WaitWorkloadFunc func(ctx context.Context, workloadID string, cond workload.Serving,
	interval, timeout time.Duration, onTick func(*workload.Workload)) (*workload.Workload, error)

// Confirm asks question, unless --yes or the environment answers, and then
// makes sure no other rollout is in flight. False with no error is a decline.
func Confirm(cmd *cobra.Command, ref idargs.Ref, question string, guard func(workloadID string) error) (bool, error) {
	confirmed, err := idargs.Confirm(cmd, question, idargs.EnvMayConsent)
	if err != nil || !confirmed {
		return false, err
	}

	if err := guard(ref.ID); err != nil {
		if errors.Is(err, workload.ErrReplacementInFlight) {
			return false, err
		}

		return false, ref.Wrap(fmt.Errorf("cannot check for a rollout in flight: %w", err))
	}

	return true, nil
}

// Follow is one wait for a rollout to end.
type Follow struct {
	Ref     idargs.Ref
	Started *workload.Replacement
	Poll    pollflags.Set
	// Quiet keeps progress off stderr, for JSON output.
	Quiet bool
	// Onto ends the progress line "Waiting for workload <id> to run on the new ...".
	Onto string
	// Failed is the error for a replacement that ended failed.
	Failed func(final *workload.Replacement, err error) error

	WaitReplacement WaitReplacementFunc
	WaitWorkload    WaitWorkloadFunc
}

// Wait waits for the replacement and then for the workload to serve from the
// new containers, within one --poll-timeout for both, and returns the
// replacement as it was last seen.
func Wait(cmd *cobra.Command, f Follow) (*workload.Replacement, error) {
	progress := func(msg string) {
		if !f.Quiet {
			fmt.Fprintln(cmd.ErrOrStderr(), msg)
		}
	}

	var last string

	begun := time.Now()

	final, err := f.WaitReplacement(cmd.Context(), f.Ref.ID, f.Started, f.Poll.Interval, f.Poll.Timeout,
		func(r *workload.Replacement) {
			if r != nil && r.Status != last {
				last = r.Status

				progress("Replacement " + r.ID + ": " + r.Status)
			}
		})
	if err != nil {
		if final != nil && workload.IsFailedReplacementStatus(final.Status) {
			return nil, f.Failed(final, err)
		}

		return nil, f.Ref.Wrap(err)
	}

	progress("Waiting for workload " + f.Ref.ID + " to run on the new " + f.Onto)

	if _, err := f.WaitWorkload(cmd.Context(), f.Ref.ID, workload.Serving{AwaitDrain: true}, f.Poll.Interval,
		BudgetLeft(f.Poll.Timeout, begun), nil); err != nil {
		return nil, f.Ref.Wrap(err)
	}

	return final, nil
}

// MinPollBudget is what the second wait gets when the first spent everything:
// enough for a look, so the error names the workload rather than the clock.
const MinPollBudget = 30 * time.Second

// BudgetLeft is the timeout less what has been spent of it since `since`.
func BudgetLeft(timeout time.Duration, since time.Time) time.Duration {
	return max(timeout-time.Since(since), MinPollBudget)
}
