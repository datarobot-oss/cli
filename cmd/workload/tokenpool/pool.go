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
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/datarobot/cli/cmd/workload/internal/idargs"
	"github.com/datarobot/cli/internal/drapi"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/datarobot/cli/internal/workload"
	"github.com/spf13/cobra"
)

const thePool = "the token pool"

// The defaults the API gives a setting PUT leaves out, which is what `set`
// shows a setting the flags do not give being reset to.
const (
	defaultSize      = "auto"
	defaultObjective = "balanced"
)

// poolFlags are the settings `set` and `update` take, kept as typed so the
// words auto and none can be told apart from a number.
type poolFlags struct {
	tokensPerMinute   string
	requestsPerMinute string
	objective         string
	ttftMs            int64
	itlMs             int64
	concurrencySlots  string
	clearLatency      bool
}

func addPoolFlags(cmd *cobra.Command, f *poolFlags, update bool) {
	cmd.Flags().StringVar(&f.tokensPerMinute, "tokens-per-minute", "",
		"The pool's total ceiling in tokens per minute, or auto. Reservations are carved from it.")
	cmd.Flags().StringVar(&f.requestsPerMinute, "requests-per-minute", "",
		"The pool's total request limit per minute, or none for no limit.")
	cmd.Flags().StringVar(&f.objective, "objective", "", "What the pool optimizes for: throughput, latency or balanced.")
	cmd.Flags().Int64Var(&f.ttftMs, "ttft-ms", 0, "Latency target: time to first token, in milliseconds.")
	cmd.Flags().Int64Var(&f.itlMs, "itl-ms", 0, "Latency target: time between tokens, in milliseconds.")
	cmd.Flags().StringVar(&f.concurrencySlots, "concurrency-slots", "",
		"The pool's concurrency slots, or auto to keep the slots it has (a new pool starts at the cluster's default).")

	if update {
		cmd.Flags().BoolVar(&f.clearLatency, "clear-latency-targets", false, "Remove the pool's latency targets.")
	}
}

// body is the request body the flags ask for: only the settings given, so a
// PATCH changes nothing else and a PUT leaves the rest to the API's defaults.
func (f poolFlags) body(cmd *cobra.Command) (map[string]any, error) {
	body, err := collect(cmd, []setting{
		{"tokens-per-minute", "tokensPerMinute", func() (any, error) {
			return parseOr("tokens-per-minute", f.tokensPerMinute, defaultSize, defaultSize)
		}},
		{"requests-per-minute", "requestsPerMinute", func() (any, error) {
			return parseOr("requests-per-minute", f.requestsPerMinute, "none", nil)
		}},
		{"objective", "objective", func() (any, error) {
			return parseChoice("objective", f.objective, "throughput", "latency", "balanced")
		}},
		{"concurrency-slots", "concurrencySlots", func() (any, error) {
			return parseOr("concurrency-slots", f.concurrencySlots, defaultSize, defaultSize)
		}},
	})
	if err != nil {
		return nil, err
	}

	latency, err := f.latencyTargets(cmd)
	if err != nil {
		return nil, err
	}

	if len(latency) > 0 {
		body["latencyTargets"] = latency
	} else if f.clearLatency {
		body["latencyTargets"] = nil
	}

	return body, nil
}

// latencyTargets is the latencyTargets object for the targets given, empty
// when none is. A target given on its own is sent on its own, and the cluster
// decides what becomes of the other.
func (f poolFlags) latencyTargets(cmd *cobra.Command) (map[string]any, error) {
	if f.clearLatency && (cmd.Flags().Changed("ttft-ms") || cmd.Flags().Changed("itl-ms")) {
		return nil, errors.New("--clear-latency-targets removes the targets that --ttft-ms and --itl-ms set; pass one or the other")
	}

	return collect(cmd, []setting{
		{"ttft-ms", "ttftMs", func() (any, error) { return positive("ttft-ms", f.ttftMs) }},
		{"itl-ms", "itlMs", func() (any, error) { return positive("itl-ms", f.itlMs) }},
	})
}

func getCmd() *cobra.Command {
	return leaf{
		use:   "get [<workload-id>]",
		short: "Show a workload's token pool.",
		long: `Show the token pool of an llm workload: its settings, how it was sized,
and what its cluster reports for it now.

` + accessHelp + `

` + idargs.HelpText + `

Example:
  dr workload token-pool get
  dr workload token-pool get 68b0c1d2e3f4a5b6c7d8e9f0 --output-format json`,
		args: cobra.MaximumNArgs(1),
		run: func(cmd *cobra.Command, ref idargs.Ref, _ []string, format outputformat.OutputFormat) error {
			pool, err := workload.GetTokenPool(ref.ID)

			return showPool(cmd, ref, format, pool, err, false)
		},
	}.command()
}

func setCmd() *cobra.Command {
	var (
		flags poolFlags
		body  map[string]any
	)

	cmd := leaf{
		use:   "set [<workload-id>]",
		short: "Create a workload's token pool, or replace all its settings.",
		long: `Create the token pool of an llm workload, or replace every one of its
settings with the ones given.

A setting not given goes back to its default: tokens per minute and
concurrency slots auto, no request limit, objective balanced, no latency
targets. To change some settings and keep the rest, use 'update'. Because
replacing can reset settings nobody named, set reads the pool first, shows
each setting that will change, and asks before sending. --yes skips the
question, not the list (which is not printed under --output-format json). A new pool has nothing to reset and is created
without asking.

A size given as a number sizes the pool by hand; auto keeps the ceiling or
slots the pool has, and sizes it by estimate again, and a new pool starts at
the cluster's default.

` + accessHelp + `

` + idargs.HelpText + `

Example:
  dr workload token-pool set --tokens-per-minute 600000 --objective latency --ttft-ms 2000
  dr workload token-pool set 68b0c1d2e3f4a5b6c7d8e9f0 --tokens-per-minute auto --yes`,
		args: cobra.MaximumNArgs(1),
		yes:  "Skip the confirmation before replacing the settings. The changes are still listed.",
		check: func(cmd *cobra.Command) (err error) {
			body, err = flags.body(cmd)

			return err
		},
		run: func(cmd *cobra.Command, ref idargs.Ref, _ []string, format outputformat.OutputFormat) error {
			confirmed, err := confirmReplace(cmd, format, ref, body)
			if err != nil || !confirmed {
				return err
			}

			pool, err := workload.PutTokenPool(ref.ID, body)

			return showPool(cmd, ref, format, pool, err, true)
		},
	}.command()

	addPoolFlags(cmd, &flags, false)

	return cmd
}

// confirmReplace lists what a PUT of body would change on the pool there is
// and asks before it is sent. A pool that does not exist yet has nothing to
// reset, so it is created without a question; a 404 from a caller without a
// role is reported by the PUT itself. False with no error is a decline.
func confirmReplace(cmd *cobra.Command, format outputformat.OutputFormat, ref idargs.Ref, body map[string]any) (bool, error) {
	current, err := workload.GetTokenPool(ref.ID)
	if err != nil {
		var httpErr *drapi.HTTPError
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusNotFound {
			return true, nil
		}

		return false, explain(ref, err, thePool, false)
	}

	changes := poolChanges(current, body)
	if len(changes) == 0 {
		return true, nil
	}

	// stderr, and not under JSON: stdout is the pool as it ends up, and a
	// JSON run keeps stderr clear for `2>&1 | jq .`.
	if format != outputformat.OutputFormatJSON {
		printChanges(cmd.ErrOrStderr(), changes)
	}

	return idargs.Confirm(cmd,
		idargs.Prompt("Replace the token pool settings of", ref, "Each setting not given is reset to its default."),
		idargs.EnvMayConsent)
}

// poolChange is one setting a PUT would change.
type poolChange struct {
	setting string
	from    string
	to      string
	reset   bool
}

// poolChanges compares the pool with what it would be after a PUT of body,
// in which every setting body leaves out takes its default.
func poolChanges(current *workload.TokenPool, body map[string]any) []poolChange {
	after := func(key string, def any) (any, bool) {
		if v, ok := body[key]; ok {
			return v, false
		}

		return def, true
	}

	var changes []poolChange

	add := func(setting, from string, to any, reset bool) {
		if s := valueCell(to); s != from {
			changes = append(changes, poolChange{setting: setting, from: from, to: s, reset: reset})
		}
	}

	to, reset := after("tokensPerMinute", defaultSize)
	add("tokensPerMinute", valueCell(current.TokensPerMinute), to, reset)

	to, reset = after("requestsPerMinute", nil)
	add("requestsPerMinute", valueCell(current.RequestsPerMinute), to, reset)

	to, reset = after("objective", defaultObjective)
	add("objective", valueCell(current.Objective), to, reset)

	to, reset = after("latencyTargets", nil)
	add("latencyTargets", latencyCell(current.LatencyTargets), latencyFromBody(to), reset)

	to, reset = after("concurrencySlots", defaultSize)
	add("concurrencySlots", valueCell(current.ConcurrencySlots), to, reset)

	return changes
}

func printChanges(w io.Writer, changes []poolChange) {
	t := newTable("SETTING", "NOW", "AFTER")

	for _, c := range changes {
		to := c.to

		switch {
		case c.reset && c.to == defaultSize:
			// auto keeps the size the pool has and sizes it by estimate
			// again, so it is not a reset to some other number.
			to += " (not given: keeps the current size)"
		case c.reset:
			to += " (not given: default)"
		}

		t.Row(c.setting, c.from, to)
	}

	fmt.Fprintln(w, "Replacing the token pool's settings changes:")
	fmt.Fprintln(w, t.String())
}

func updateCmd() *cobra.Command {
	var (
		flags poolFlags
		body  map[string]any
	)

	cmd := leaf{
		use:   "update [<workload-id>]",
		short: "Change some of a workload's token pool settings.",
		long: `Change only the token pool settings given, leaving the rest as they are,
while the workload runs. At least one setting is needed.

--requests-per-minute none removes the request limit and
--clear-latency-targets removes the latency targets. A latency target given
on its own is sent on its own; whether the other target is kept is up to
the workload's cluster, so give both to be sure of them.

` + accessHelp + `

` + idargs.HelpText + `

Example:
  dr workload token-pool update --tokens-per-minute 900000
  dr workload token-pool update 68b0c1d2e3f4a5b6c7d8e9f0 --requests-per-minute none`,
		args: cobra.MaximumNArgs(1),
		check: func(cmd *cobra.Command) (err error) {
			body, err = flags.body(cmd)

			return needsAChange(body, err)
		},
		run: func(cmd *cobra.Command, ref idargs.Ref, _ []string, format outputformat.OutputFormat) error {
			pool, err := workload.UpdateTokenPool(ref.ID, body)

			return showPool(cmd, ref, format, pool, err, true)
		},
	}.command()

	addPoolFlags(cmd, &flags, true)

	return cmd
}

func deleteCmd() *cobra.Command {
	return leaf{
		use:   "delete [<workload-id>]",
		short: "Delete a workload's token pool.",
		long: `Delete the token pool of an llm workload, with its reservations and
entitlements.

Without --yes the command asks for confirmation.

` + accessHelp + `

` + idargs.HelpText + `

Example:
  dr workload token-pool delete
  dr workload token-pool delete 68b0c1d2e3f4a5b6c7d8e9f0 --yes`,
		args:     cobra.MaximumNArgs(1),
		yes:      "Skip the confirmation prompt.",
		noOutput: true,
		run: func(cmd *cobra.Command, ref idargs.Ref, _ []string, _ outputformat.OutputFormat) error {
			return deleteAfterConfirm(cmd, ref, thePool, "Its reservations and entitlements are deleted with it.",
				func() error { return workload.DeleteTokenPool(ref.ID) },
				"Deleted the token pool of workload "+ref.ID)
		},
	}.command()
}

// showPool prints the pool a call answered, or explains its error.
func showPool(cmd *cobra.Command, ref idargs.Ref, format outputformat.OutputFormat, pool *workload.TokenPool,
	err error, change bool,
) error {
	if err != nil {
		return explain(ref, err, thePool, change)
	}

	return renderPool(cmd.OutOrStdout(), format, pool)
}
