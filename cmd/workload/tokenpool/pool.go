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
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/datarobot/cli/cmd/internal/pollflags"
	"github.com/datarobot/cli/cmd/workload/internal/idargs"
	"github.com/datarobot/cli/cmd/workload/internal/rollout"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/datarobot/cli/internal/workload"
	"github.com/datarobot/cli/internal/workload/apiclient"
	"github.com/datarobot/cli/tui"
	"github.com/spf13/cobra"
)

// Test seams for the waits. The reads and the change go through the fake API.
var (
	guardFn           = workload.RefuseActiveReplacement
	waitReplacementFn = workload.WaitForReplacement
	waitWorkloadFn    = workload.WaitForWorkload
)

// A change is a rolling replacement, and a measured pool is measured before
// the new containers serve, so the wait is the settings change's or longer.
const (
	settleInterval = 10 * time.Second
	settleTimeout  = 30 * time.Minute
)

func getCmd() *cobra.Command {
	return leaf{
		use:   "get [<workload-id>]",
		short: "Show a workload's token governance.",
		long: `Show the token governance of an llm workload: runtime.tokenGovernance, what
was asked for, and runtime.resolvedTokenGovernance, the platform's
measurement of the pool's size, both as the workload's current containers
have them. A change still being rolled out is named below them.

` + accessHelp + `

` + idargs.HelpText + `

Example:
  dr workload token-pool get
  dr workload token-pool get 68b0c1d2e3f4a5b6c7d8e9f0 --output-format json`,
		run: func(cmd *cobra.Command, ref idargs.Ref, format outputformat.OutputFormat, _ pollflags.Set) error {
			settings, err := workload.GetWorkloadSettings(ref.ID)
			if err != nil {
				return ref.Wrap(err)
			}

			return renderSettings(cmd.OutOrStdout(), format, ref.ID, "", settings, settings.Replacement)
		},
	}.command()
}

// limitsFlags are the flags of set, one per field of tokenGovernance.limits.
type limitsFlags struct {
	maxTokensPer1Minute   int64
	maxRequestsPer1Minute int64
	maxTokensPer1Day      int64
	maxRequestsPer1Day    int64
	maxRequestsInFlight   int64
}

// limits is the limits object the flags ask for, with only the optional
// limits given. Each is checked above zero, as the platform requires.
func (f limitsFlags) limits(cmd *cobra.Command) (*workload.TokenLimits, error) {
	if err := positive("max-tokens-per-1-minute", f.maxTokensPer1Minute); err != nil {
		return nil, err
	}

	limits := &workload.TokenLimits{MaxTokensPer1Minute: f.maxTokensPer1Minute}

	for _, o := range []struct {
		flag string
		n    int64
		to   **int64
	}{
		{"max-requests-per-1-minute", f.maxRequestsPer1Minute, &limits.MaxRequestsPer1Minute},
		{"max-tokens-per-1-day", f.maxTokensPer1Day, &limits.MaxTokensPer1Day},
		{"max-requests-per-1-day", f.maxRequestsPer1Day, &limits.MaxRequestsPer1Day},
		{"max-requests-in-flight", f.maxRequestsInFlight, &limits.MaxRequestsInFlight},
	} {
		if !cmd.Flags().Changed(o.flag) {
			continue
		}

		if err := positive(o.flag, o.n); err != nil {
			return nil, err
		}

		n := o.n
		*o.to = &n
	}

	return limits, nil
}

func positive(flag string, n int64) error {
	if n <= 0 {
		return fmt.Errorf("--%s %d: want a whole number above zero", flag, n)
	}

	return nil
}

func setCmd() *cobra.Command {
	var (
		flags limitsFlags
		spec  workload.TokenGovernance
	)

	cmd := leaf{
		use:   "set [<workload-id>]",
		short: "Govern a workload's tokens with stated limits.",
		long: `Turn on token governance for an llm workload with limits you state, so no
measurement runs: runtime.tokenGovernance becomes {"enabled": true,
"limits": {...}}. This replaces any earlier token governance, a measured one
included, and the deprecated runtime.tokenGrid, which the platform does not
take beside it. --max-tokens-per-1-minute is required; a limit not given is left
out, and the platform derives maxRequestsPer1Minute from it.

` + changeHelp + `

` + accessHelp + `

` + idargs.HelpText + `

Example:
  dr workload token-pool set --max-tokens-per-1-minute 600000
  dr workload token-pool set 68b0c1d2e3f4a5b6c7d8e9f0 --max-tokens-per-1-minute 600000 --max-requests-in-flight 32 --wait`,
		change: true,
		check: func(cmd *cobra.Command) error {
			limits, err := flags.limits(cmd)
			spec = workload.TokenGovernance{Enabled: true, Limits: limits}

			return err
		},
		run: func(cmd *cobra.Command, ref idargs.Ref, format outputformat.OutputFormat, poll pollflags.Set) error {
			return apply(cmd, format, ref, spec, poll)
		},
	}.command()

	cmd.Flags().Int64Var(&flags.maxTokensPer1Minute, "max-tokens-per-1-minute", 0,
		"Tokens per minute the pool admits, input and output together. Required.")
	cmd.Flags().Int64Var(&flags.maxRequestsPer1Minute, "max-requests-per-1-minute", 0, "Requests per minute the pool admits.")
	cmd.Flags().Int64Var(&flags.maxTokensPer1Day, "max-tokens-per-1-day", 0, "Tokens per day the pool admits, input and output together.")
	cmd.Flags().Int64Var(&flags.maxRequestsPer1Day, "max-requests-per-1-day", 0, "Requests per day the pool admits.")
	cmd.Flags().Int64Var(&flags.maxRequestsInFlight, "max-requests-in-flight", 0, "Most requests the pool lets run at the same time.")

	_ = cmd.MarkFlagRequired("max-tokens-per-1-minute")

	return cmd
}

func autoSizeCmd() *cobra.Command {
	return leaf{
		use:   "auto-size [<workload-id>]",
		short: "Govern a workload's tokens with limits the platform measures.",
		long: `Turn on token governance for an llm workload and have the platform measure
the pool's size once the model serves: runtime.tokenGovernance becomes
{"enabled": true, "optimizeFor": "throughput"}, the one target there is.
The measurement finds the most tokens per minute the model serves, and the
requests per minute and requests in flight at that point. This replaces any
earlier token governance, stated limits included, and the deprecated
runtime.tokenGrid, which the platform does not take beside it.

The new containers start serving once the measurement is done, so --wait
covers it; 'get' shows it in runtime.resolvedTokenGovernance (state sizing,
ready or failed) once those containers are the workload's.

` + changeHelp + `

` + accessHelp + `

` + idargs.HelpText + `

Example:
  dr workload token-pool auto-size
  dr workload token-pool auto-size 68b0c1d2e3f4a5b6c7d8e9f0 --wait`,
		change: true,
		run: func(cmd *cobra.Command, ref idargs.Ref, format outputformat.OutputFormat, poll pollflags.Set) error {
			target := workload.OptimizeForThroughput

			return apply(cmd, format, ref, workload.TokenGovernance{Enabled: true, OptimizeFor: &target}, poll)
		},
	}.command()
}

func disableCmd() *cobra.Command {
	return leaf{
		use:   "disable [<workload-id>]",
		short: "Turn off a workload's token governance.",
		long: `Turn off token governance for an llm workload: runtime.tokenGovernance
becomes {"enabled": false}, and the workload's tokens are no longer metered
by its token governance pool. The deprecated runtime.tokenGrid, if the
workload has it, is left as it is.

` + changeHelp + `

` + accessHelp + `

` + idargs.HelpText + `

Example:
  dr workload token-pool disable
  dr workload token-pool disable 68b0c1d2e3f4a5b6c7d8e9f0 --yes`,
		change: true,
		run: func(cmd *cobra.Command, ref idargs.Ref, format outputformat.OutputFormat, poll pollflags.Set) error {
			return apply(cmd, format, ref, workload.TokenGovernance{Enabled: false}, poll)
		},
	}.command()
}

// changeHelp is what every change says about how it is carried out.
const changeHelp = `The change is a settings update (PATCH /api/v2/workloads/{id}/settings/):
the runtime is read, sent back whole with tokenGovernance replaced, and the
platform rolls the workload onto new containers while the old ones keep
answering. That is why the command asks first; --yes skips the question,
not the announcement. A change is refused while another replacement is in
flight. Without --wait the command returns once the platform has accepted
the change; with --wait it follows the replacement until the workload runs
on the new containers, then prints the token governance they have.`

// apply sends spec as the workload's token governance and, with --wait,
// follows the rollout to its end.
func apply(cmd *cobra.Command, format outputformat.OutputFormat, ref idargs.Ref, spec workload.TokenGovernance,
	poll pollflags.Set,
) error {
	confirmed, err := consent(cmd, ref)
	if err != nil || !confirmed {
		return err
	}

	// Read after the question, not before: the runtime goes back whole, so a
	// copy taken before it could revert a change made while it stood.
	settings, err := workload.GetWorkloadSettings(ref.ID)
	if err != nil {
		return ref.Wrap(err)
	}

	runtime, err := settings.WithTokenGovernance(spec)
	if err != nil {
		return ref.Wrap(err)
	}

	started, err := workload.UpdateWorkloadSettings(ref.ID, runtime)
	if err != nil {
		return ref.Wrap(fmt.Errorf("cannot change the token governance: %w", apiclient.LiftDetail(err)))
	}

	// Said after the send, so a refused change announces no restart. Not
	// under JSON, where stderr is kept clear for `2>&1 | jq .`.
	text := format != outputformat.OutputFormatJSON
	if text {
		fmt.Fprintln(cmd.ErrOrStderr(),
			"The change rolls the workload's containers; the endpoint keeps answering "+
				"from the previous generation until the new one is ready.")
	}

	if poll.Wait {
		return follow(cmd, format, ref, spec, started, poll)
	}

	if err := renderRequested(cmd.OutOrStdout(), format, ref.ID, spec, started); err != nil || !text {
		return err
	}

	tui.PrintNextSteps(cmd.ErrOrStderr(), tui.NextStep{
		Command:     "dr workload token-pool get " + ref.ID,
		Description: "Check the token governance once the rollout is done",
	})

	return nil
}

// consent asks, unless --yes or the environment answers, and then makes sure
// no other rollout is in flight. False with no error is a decline.
func consent(cmd *cobra.Command, ref idargs.Ref) (bool, error) {
	return rollout.Confirm(cmd, ref,
		idargs.Prompt("Change the token governance of", ref, "The change rolls its containers onto the new runtime."),
		guardFn)
}

// follow waits for the rollout and prints the token governance the workload
// runs with at the end. Governance read back that is not what was sent, or a
// measurement that failed, is an error.
func follow(cmd *cobra.Command, format outputformat.OutputFormat, ref idargs.Ref, spec workload.TokenGovernance,
	started *workload.Replacement, poll pollflags.Set,
) error {
	final, err := rollout.Wait(cmd, rollout.Follow{
		Ref:     ref,
		Started: started,
		Poll:    poll,
		Quiet:   format == outputformat.OutputFormatJSON,
		Onto:    "containers",
		Failed: func(final *workload.Replacement, err error) error {
			return fmt.Errorf("the token governance change for workload %s ended as %s, so it still runs with "+
				"the runtime it had; check 'dr workload token-pool get %s': %w", ref.ID, final.Status, ref.ID, err)
		},
		WaitReplacement: waitReplacementFn,
		WaitWorkload:    waitWorkloadFn,
	})
	if err != nil {
		return err
	}

	settings, err := workload.GetWorkloadSettings(ref.ID)
	if err != nil {
		return ref.Wrap(err)
	}

	governance, err := settings.TokenGovernance()
	if err != nil {
		return ref.Wrap(err)
	}

	if !matches(spec, governance.TokenGovernance) {
		return fmt.Errorf("the rollout settled but workload %s does not run with the token governance sent (%s); "+
			"the platform may not support runtime.tokenGovernance: check 'dr workload token-pool get %s'",
			ref.ID, spell(governance.TokenGovernance), ref.ID)
	}

	// The read-back says the governance is the one sent; "applied" also needs
	// the replacement's own completed status, which a rollout collected
	// before the first poll does not leave behind.
	status := "unconfirmed"
	if final != nil && strings.EqualFold(final.Status, workload.ReplacementStatusCompleted) {
		status = "applied"
	}

	if err := renderSettings(cmd.OutOrStdout(), format, ref.ID, status, settings, final); err != nil {
		return err
	}

	if r := governance.ResolvedTokenGovernance; r != nil && r.State == workload.TokenGovernanceFailed {
		return fmt.Errorf("the measurement of workload %s's token pool failed: %s", ref.ID, valueCell(r.Reason))
	}

	return nil
}

// matches reports whether the governance read back is the one sent. A limit
// the spec leaves out may be filled in by the platform, so only the limits
// sent are compared.
func matches(spec workload.TokenGovernance, got *workload.TokenGovernance) bool {
	if !spec.Enabled {
		return got == nil || !got.Enabled
	}

	if got == nil || !got.Enabled {
		return false
	}

	if spec.OptimizeFor != nil && !samePtr(spec.OptimizeFor, got.OptimizeFor) {
		return false
	}

	return limitsMatch(spec.Limits, got.Limits)
}

func limitsMatch(spec, got *workload.TokenLimits) bool {
	if spec == nil {
		return got == nil
	}

	if got == nil || got.MaxTokensPer1Minute != spec.MaxTokensPer1Minute {
		return false
	}

	for _, pair := range [][2]*int64{
		{spec.MaxRequestsPer1Minute, got.MaxRequestsPer1Minute},
		{spec.MaxTokensPer1Day, got.MaxTokensPer1Day},
		{spec.MaxRequestsPer1Day, got.MaxRequestsPer1Day},
		{spec.MaxRequestsInFlight, got.MaxRequestsInFlight},
	} {
		if pair[0] != nil && !samePtr(pair[0], pair[1]) {
			return false
		}
	}

	return true
}

func samePtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == b
	}

	return *a == *b
}

// spell is the governance read back, for an error: its JSON, or "none".
func spell(g *workload.TokenGovernance) string {
	if g == nil {
		return "none"
	}

	b, err := json.Marshal(g)
	if err != nil {
		return fmt.Sprint(*g)
	}

	return string(b)
}
