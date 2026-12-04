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

	"github.com/datarobot/cli/cmd/workload/internal/idargs"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/datarobot/cli/internal/workload"
	"github.com/spf13/cobra"
)

func reservationCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "reservation",
		Aliases: []string{"reservations"},
		Short:   "Manage the reservations on a workload's token pool.",
		Long: `Manage the reservations on the token pool of an llm workload. A
reservation keeps part of the pool's capacity for named users. A member
draws from it only through a guaranteed entitlement that names it, which
stays Pending until the reservation is Active.

Only a reservation's window can change; to change its members or capacity,
delete it and create it again.

` + accessHelp,
	}

	cmd.AddCommand(
		reservationListCmd(),
		reservationGetCmd(),
		reservationCreateCmd(),
		reservationUpdateCmd(),
		reservationDeleteCmd(),
	)

	return cmd
}

func reservationLabel(name string) string {
	return "reservation " + name
}

func reservationListCmd() *cobra.Command {
	return leaf{
		use:   "list [<workload-id>]",
		short: "List the reservations on a workload's token pool.",
		long: `List the reservations on the token pool of an llm workload, with what the
cluster reports for each: its phase and how many members have an
entitlement on it.

` + idargs.HelpText + `

Example:
  dr workload token-pool reservation list
  dr workload token-pool reservation list 68b0c1d2e3f4a5b6c7d8e9f0 --output-format json`,
		args: cobra.MaximumNArgs(1),
		run: func(cmd *cobra.Command, ref idargs.Ref, _ []string, format outputformat.OutputFormat) error {
			list, err := workload.ListTokenReservations(ref.ID)
			if err != nil {
				return explain(ref, err, thePool, false)
			}

			return renderReservations(cmd.OutOrStdout(), format, ref.ID, list)
		},
	}.command()
}

func reservationGetCmd() *cobra.Command {
	return leaf{
		use:   "get [<workload-id>] <name>",
		short: "Show one reservation on a workload's token pool.",
		long: `Show one reservation on the token pool of an llm workload, with its
phase and, while it is Pending or Rejected, the reason.

` + idargs.HelpText + `

` + targetHelp + `

Example:
  dr workload token-pool reservation get launch-team
  dr workload token-pool reservation get 68b0c1d2e3f4a5b6c7d8e9f0 launch-team`,
		args:    cobra.RangeArgs(1, 2),
		objects: 1,
		run: func(cmd *cobra.Command, ref idargs.Ref, rest []string, format outputformat.OutputFormat) error {
			r, err := workload.GetTokenReservation(ref.ID, rest[0])

			return showReservation(cmd, ref, format, r, err, reservationLabel(rest[0]), false)
		},
	}.command()
}

func reservationCreateCmd() *cobra.Command {
	var (
		memberIDs         []string
		tokensPerMinute   int64
		requestsPerMinute int64
		start, end        string
		body              map[string]any
	)

	cmd := leaf{
		use:   "create [<workload-id>] <name>",
		short: "Create a reservation on a workload's token pool.",
		long: `Keep part of the token pool's capacity for named users.

The name is unique in the pool: lower-case letters, digits and hyphens.
--member names a user the capacity is kept for, by user id or me; repeat it,
or separate ids with commas. --tokens-per-minute is the capacity kept, a
multiple of 60; one larger than the pool has left is refused. The window
is optional: without --start the reservation holds from now, without --end
until it is deleted.

A reservation starts Pending. Give each member a guaranteed entitlement on
it with 'dr workload token-pool entitlement create <user-id|me>
--service-class guaranteed --reservation <name>'; it stays Pending until
the reservation is Active.

` + idargs.HelpText + `

` + targetHelp + `

Example:
  dr workload token-pool reservation create launch-team --member me --tokens-per-minute 30000
  dr workload token-pool reservation create 68b0c1d2e3f4a5b6c7d8e9f0 launch-team \
    --member 68f0b1c2d3e4f5a60718293b --tokens-per-minute 60000 \
    --start 2026-01-05T09:00:00Z --end 2026-01-09T17:00:00Z`,
		args:    cobra.RangeArgs(1, 2),
		objects: 1,
		check: func(cmd *cobra.Command) (err error) {
			body, err = reservationBody(cmd, tokensPerMinute, requestsPerMinute, start, end)

			return err
		},
		run: func(cmd *cobra.Command, ref idargs.Ref, rest []string, format outputformat.OutputFormat) error {
			users, err := resolveUsers(memberIDs)
			if err != nil {
				return err
			}

			body["name"] = rest[0]
			body["members"] = map[string]any{"userIds": users}

			r, err := workload.CreateTokenReservation(ref.ID, body)

			return showReservation(cmd, ref, format, r, err, thePool, true)
		},
	}.command()

	cmd.Flags().StringSliceVar(&memberIDs, "member", nil, "A user the capacity is kept for: a user id, or me. Repeatable.")
	cmd.Flags().Int64Var(&tokensPerMinute, "tokens-per-minute", 0, "The capacity kept for the members, a multiple of 60.")
	cmd.Flags().Int64Var(&requestsPerMinute, "requests-per-minute", 0, "The members' request limit per minute.")
	addWindowFlags(cmd, &start, &end)

	_ = cmd.MarkFlagRequired("member")
	_ = cmd.MarkFlagRequired("tokens-per-minute")

	return cmd
}

func reservationUpdateCmd() *cobra.Command {
	var (
		start, end  string
		clearWindow bool
		window      map[string]any
	)

	cmd := leaf{
		use:   "update [<workload-id>] <name>",
		short: "Change when a reservation on a workload's token pool holds.",
		long: `Change the window of a reservation, the one thing about it that can
change. To change its members or capacity, delete it and create it again.

The window is replaced as a whole: a bound not given is open, so --end on
its own makes the reservation hold from now. --clear-window makes it hold
from now until it is deleted.

` + idargs.HelpText + `

` + targetHelp + `

Example:
  dr workload token-pool reservation update launch-team --end 2026-01-16T17:00:00Z
  dr workload token-pool reservation update 68b0c1d2e3f4a5b6c7d8e9f0 launch-team --clear-window`,
		args:    cobra.RangeArgs(1, 2),
		objects: 1,
		check: func(cmd *cobra.Command) (err error) {
			window, err = windowBody(cmd, start, end)
			if err != nil {
				return err
			}

			switch {
			case clearWindow && window != nil:
				return errors.New("--clear-window removes the window that --start and --end set; pass one or the other")
			case !clearWindow && window == nil:
				return errors.New("nothing to update: pass --start, --end or --clear-window")
			}

			return nil
		},
		run: func(cmd *cobra.Command, ref idargs.Ref, rest []string, format outputformat.OutputFormat) error {
			// A nil map is JSON null, which is how the API reads "from now,
			// until deleted".
			r, err := workload.UpdateTokenReservation(ref.ID, rest[0], map[string]any{"window": window})

			return showReservation(cmd, ref, format, r, err, reservationLabel(rest[0]), true)
		},
	}.command()

	addWindowFlags(cmd, &start, &end)
	cmd.Flags().BoolVar(&clearWindow, "clear-window", false, "Make the reservation hold from now until it is deleted.")

	return cmd
}

func reservationDeleteCmd() *cobra.Command {
	return leaf{
		use:   "delete [<workload-id>] <name>",
		short: "Delete a reservation on a workload's token pool.",
		long: `Delete a reservation, with its members' entitlements on it.

Without --yes the command asks for confirmation.

` + idargs.HelpText + `

` + targetHelp + `

Example:
  dr workload token-pool reservation delete launch-team
  dr workload token-pool reservation delete 68b0c1d2e3f4a5b6c7d8e9f0 launch-team --yes`,
		args:     cobra.RangeArgs(1, 2),
		objects:  1,
		yes:      "Skip the confirmation prompt.",
		noOutput: true,
		run: func(cmd *cobra.Command, ref idargs.Ref, rest []string, _ outputformat.OutputFormat) error {
			name := rest[0]

			return deleteAfterConfirm(cmd, ref, reservationLabel(name), "Its members' entitlements on it are deleted with it.",
				func() error { return workload.DeleteTokenReservation(ref.ID, name) },
				"Deleted reservation "+name+" from the token pool of workload "+ref.ID)
		},
	}.command()
}

// reservationBody is the body of a create, less the name and members, which
// need the workload resolved and me looked up.
func reservationBody(cmd *cobra.Command, tokensPerMinute, requestsPerMinute int64, start, end string) (map[string]any, error) {
	body, err := collect(cmd, []setting{
		{"tokens-per-minute", "tokensPerMinute", func() (any, error) {
			return positive("tokens-per-minute", tokensPerMinute)
		}},
		{"requests-per-minute", "requestsPerMinute", func() (any, error) {
			return positive("requests-per-minute", requestsPerMinute)
		}},
	})
	if err != nil {
		return nil, err
	}

	window, err := windowBody(cmd, start, end)
	if err != nil {
		return nil, err
	}

	if window != nil {
		body["window"] = window
	}

	return body, nil
}

// showReservation prints the reservation a call answered, or explains its
// error.
func showReservation(cmd *cobra.Command, ref idargs.Ref, format outputformat.OutputFormat, r *workload.TokenReservation,
	err error, what string, change bool,
) error {
	if err != nil {
		return explain(ref, err, what, change)
	}

	return renderReservation(cmd.OutOrStdout(), format, r)
}

func addWindowFlags(cmd *cobra.Command, start, end *string) {
	cmd.Flags().StringVar(start, "start", "",
		"When the reservation starts holding, an RFC 3339 timestamp with a UTC offset. Default: now.")
	cmd.Flags().StringVar(end, "end", "",
		"When the reservation stops holding, an RFC 3339 timestamp with a UTC offset. Default: until deleted.")
}

// windowBody is the window object for the bounds given, nil when neither is.
func windowBody(cmd *cobra.Command, start, end string) (map[string]any, error) {
	window, err := collect(cmd, []setting{
		{"start", "start", func() (any, error) { return parseTime("start", start) }},
		{"end", "end", func() (any, error) { return parseTime("end", end) }},
	})
	if err != nil || len(window) == 0 {
		return nil, err
	}

	return window, nil
}

// resolveUsers resolves each user id, me included, looking the caller up at
// most once.
func resolveUsers(users []string) ([]string, error) {
	out := make([]string, 0, len(users))

	var self string

	for _, u := range users {
		if u == me && self != "" {
			out = append(out, self)

			continue
		}

		id, err := resolveUser(u)
		if err != nil {
			return nil, err
		}

		if u == me {
			self = id
		}

		out = append(out, id)
	}

	return out, nil
}
