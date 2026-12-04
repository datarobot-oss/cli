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
	"strconv"
	"strings"

	"github.com/datarobot/cli/cmd/workload/internal/idargs"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/datarobot/cli/internal/workload"
	"github.com/spf13/cobra"
)

// defaultWord is what an entitlement limit takes to go back to the
// cluster's default, which the API spells null.
const defaultWord = "default"

func entitlementCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "entitlement",
		Aliases: []string{"entitlements"},
		Short:   "Manage the entitlements on a workload's token pool.",
		Long: `Manage the entitlements on the token pool of an llm workload. An
entitlement lets one user draw from the pool with a service class and a
share: spot from the pool's shared budget, or guaranteed from one of its
reservations the user is a member of. Access to the model itself stays a matter of the workload's roles.

A user is named by user id, or by me for yourself.

` + accessHelp,
	}

	cmd.AddCommand(
		entitlementListCmd(),
		entitlementGetCmd(),
		entitlementCreateCmd(),
		entitlementUpdateCmd(),
		entitlementDeleteCmd(),
	)

	return cmd
}

func entitlementLabel(userID string) string {
	return "the entitlement of user " + userID
}

// entitlementFlags are the settings `create` and `update` take.
type entitlementFlags struct {
	reservation       string
	serviceClass      string
	tokensPerMinute   int64
	concurrency       string
	requestsPerMinute string
	overShareLimit    string
}

func addEntitlementFlags(cmd *cobra.Command, f *entitlementFlags) {
	cmd.Flags().StringVar(&f.reservation, "reservation", "",
		"The reservation a guaranteed entitlement draws from. Needs --service-class guaranteed.")
	cmd.Flags().StringVar(&f.serviceClass, "service-class", "",
		"The user's service class: spot, from the pool's shared budget, or guaranteed, which needs --reservation.")
	cmd.Flags().Int64Var(&f.tokensPerMinute, "tokens-per-minute", 0,
		"The user's share weight in tokens per minute, and the floor of a guaranteed entitlement.")
	cmd.Flags().StringVar(&f.concurrency, "concurrency", "",
		"The user's concurrent requests, or default for the cluster's default.")
	cmd.Flags().StringVar(&f.requestsPerMinute, "requests-per-minute", "",
		"The user's request limit per minute, or default for the cluster's default.")
	cmd.Flags().StringVar(&f.overShareLimit, "over-share-limit", "",
		"How far past their share the user may draw when there is room, at least 1, or default.")
}

// body is the request body the flags ask for: only the fields given. A
// guaranteed entitlement names a reservation and a spot one does not, so
// --service-class guaranteed and --reservation come together or not at all.
func (f entitlementFlags) body(cmd *cobra.Command) (map[string]any, error) {
	body, err := f.settings(cmd)
	if err != nil {
		return nil, err
	}

	guaranteed := body["serviceClass"] == "guaranteed"
	_, reservation := body["reservation"]

	switch {
	case guaranteed && !reservation:
		return nil, errors.New("--service-class guaranteed needs --reservation: name the reservation the user draws from")
	case reservation && !guaranteed:
		return nil, errors.New("--reservation needs --service-class guaranteed: a spot entitlement draws from the pool's shared budget")
	}

	return body, nil
}

func (f entitlementFlags) settings(cmd *cobra.Command) (map[string]any, error) {
	return collect(cmd, []setting{
		{"reservation", "reservation", func() (any, error) {
			if strings.TrimSpace(f.reservation) == "" {
				return nil, errors.New("--reservation is empty: name the reservation a guaranteed entitlement draws from")
			}

			return strings.TrimSpace(f.reservation), nil
		}},
		{"service-class", "serviceClass", func() (any, error) {
			return parseChoice("service-class", f.serviceClass, "spot", "guaranteed")
		}},
		{"tokens-per-minute", "tokensPerMinute", func() (any, error) {
			return positive("tokens-per-minute", f.tokensPerMinute)
		}},
		{"concurrency", "concurrency", func() (any, error) {
			return parseOr("concurrency", f.concurrency, defaultWord, nil)
		}},
		{"requests-per-minute", "requestsPerMinute", func() (any, error) {
			return parseOr("requests-per-minute", f.requestsPerMinute, defaultWord, nil)
		}},
		{"over-share-limit", "overShareLimit", func() (any, error) { return parseOverShare(f.overShareLimit) }},
	})
}

// parseOverShare reads a multiple of the user's share, at least 1, or
// default for null.
func parseOverShare(value string) (any, error) {
	value = strings.TrimSpace(value)
	if value == defaultWord {
		return nil, nil
	}

	f, err := strconv.ParseFloat(value, 64)
	if err != nil || f < 1 {
		return nil, fmt.Errorf("--over-share-limit %q: want a number of at least 1, or %s", value, defaultWord)
	}

	return f, nil
}

func entitlementListCmd() *cobra.Command {
	return leaf{
		use:   "list [<workload-id>]",
		short: "List the entitlements on a workload's token pool.",
		long: `List the entitlements on the token pool of an llm workload and its
reservations. The workload's owner sees every entitlement, anyone else with
access only their own.

` + idargs.HelpText + `

Example:
  dr workload token-pool entitlement list
  dr workload token-pool entitlement list 68b0c1d2e3f4a5b6c7d8e9f0 --output-format json`,
		args: cobra.MaximumNArgs(1),
		run: func(cmd *cobra.Command, ref idargs.Ref, _ []string, format outputformat.OutputFormat) error {
			list, err := workload.ListTokenEntitlements(ref.ID)
			if err != nil {
				return explain(ref, err, thePool, false)
			}

			return renderEntitlements(cmd.OutOrStdout(), format, ref.ID, list)
		},
	}.command()
}

func entitlementGetCmd() *cobra.Command {
	return leaf{
		use:   "get [<workload-id>] [<user-id>|me]",
		short: "Show one user's entitlement on a workload's token pool.",
		long: `Show one user's entitlement on the token pool of an llm workload. With no
user, it is your own. Anyone but the workload's owner can read only their
own.

` + idargs.HelpText + ` Because the user is optional too, one argument is
the workload id, except me, which is always the user.

Example:
  dr workload token-pool entitlement get
  dr workload token-pool entitlement get 68b0c1d2e3f4a5b6c7d8e9f0
  dr workload token-pool entitlement get 68b0c1d2e3f4a5b6c7d8e9f0 68f0b1c2d3e4f5a60718293b`,
		args: cobra.MaximumNArgs(2),
		// One argument is the workload, unless it is me: a user given alone
		// with no workload would make the workload optional in two places at
		// once.
		split: func(args []string) (lead, rest []string) {
			if len(args) == 2 || (len(args) == 1 && args[0] == me) {
				return args[:len(args)-1], args[len(args)-1:]
			}

			return args, nil
		},
		run: func(cmd *cobra.Command, ref idargs.Ref, rest []string, format outputformat.OutputFormat) error {
			user := me
			if len(rest) == 1 {
				user = rest[0]
			}

			userID, err := resolveUser(user)
			if err != nil {
				return err
			}

			e, err := workload.GetTokenEntitlement(ref.ID, userID)
			if err != nil && user != me {
				// Only the owner reads another user's entitlement; anyone
				// else is answered 404 for it.
				return explainWho(ref, err, entitlementLabel(userID),
					"or you have no role on that workload, or only its owner can read another user's entitlement")
			}

			return showEntitlement(cmd, ref, format, e, err, entitlementLabel(userID), false)
		},
	}.command()
}

func entitlementCreateCmd() *cobra.Command {
	var (
		flags entitlementFlags
		body  map[string]any
	)

	cmd := leaf{
		use:   "create [<workload-id>] <user-id|me>",
		short: "Let a user draw from a workload's token pool.",
		long: `Let a user draw from the token pool of an llm workload. A spot
entitlement draws from the pool's shared budget. A guaranteed one draws
from the reservation named by --reservation, and the two flags come
together: it stays Pending until the reservation is Active, and the user's
requests are refused while the reservation is missing or ended or the user
is not one of its members.

Each setting not given takes the API's default: service class spot, a share
of 6000 tokens per minute, and the cluster's defaults for the limits.

` + idargs.HelpText + `

` + targetHelp + `

Example:
  dr workload token-pool entitlement create me
  dr workload token-pool entitlement create 68b0c1d2e3f4a5b6c7d8e9f0 68f0b1c2d3e4f5a60718293b \
    --service-class guaranteed --tokens-per-minute 12000 --reservation launch-team`,
		args:    cobra.RangeArgs(1, 2),
		objects: 1,
		check: func(cmd *cobra.Command) (err error) {
			body, err = flags.body(cmd)

			return err
		},
		run: func(cmd *cobra.Command, ref idargs.Ref, rest []string, format outputformat.OutputFormat) error {
			userID, err := resolveUser(rest[0])
			if err != nil {
				return err
			}

			body["userId"] = userID

			e, err := workload.CreateTokenEntitlement(ref.ID, body)

			return showEntitlement(cmd, ref, format, e, err, thePool, true)
		},
	}.command()

	addEntitlementFlags(cmd, &flags)

	return cmd
}

func entitlementUpdateCmd() *cobra.Command {
	var (
		flags entitlementFlags
		body  map[string]any
	)

	cmd := leaf{
		use:   "update [<workload-id>] <user-id|me>",
		short: "Change a user's entitlement on a workload's token pool.",
		long: `Change only the entitlement settings given, leaving the rest as they are.
At least one setting is needed. A limit given as default goes back to the
cluster's default. --service-class guaranteed and --reservation come
together, so a reservation is only ever named with its class. The user
cannot change: delete the entitlement and create it again.

` + idargs.HelpText + `

` + targetHelp + `

Example:
  dr workload token-pool entitlement update me --tokens-per-minute 12000
  dr workload token-pool entitlement update 68b0c1d2e3f4a5b6c7d8e9f0 68f0b1c2d3e4f5a60718293b --concurrency default`,
		args:    cobra.RangeArgs(1, 2),
		objects: 1,
		check: func(cmd *cobra.Command) (err error) {
			body, err = flags.body(cmd)

			return needsAChange(body, err)
		},
		run: func(cmd *cobra.Command, ref idargs.Ref, rest []string, format outputformat.OutputFormat) error {
			userID, err := resolveUser(rest[0])
			if err != nil {
				return err
			}

			e, err := workload.UpdateTokenEntitlement(ref.ID, userID, body)

			return showEntitlement(cmd, ref, format, e, err, entitlementLabel(userID), true)
		},
	}.command()

	addEntitlementFlags(cmd, &flags)

	return cmd
}

// showEntitlement prints the entitlement a call answered, or explains its
// error.
func showEntitlement(cmd *cobra.Command, ref idargs.Ref, format outputformat.OutputFormat, e *workload.TokenEntitlement,
	err error, what string, change bool,
) error {
	if err != nil {
		return explain(ref, err, what, change)
	}

	return renderEntitlement(cmd.OutOrStdout(), format, e)
}

func entitlementDeleteCmd() *cobra.Command {
	return leaf{
		use:   "delete [<workload-id>] <user-id|me>",
		short: "Revoke a user's entitlements on a workload's token pool.",
		long: `Revoke a user's entitlements, on the pool and on its reservations.

Without --yes the command asks for confirmation.

` + idargs.HelpText + `

` + targetHelp + `

Example:
  dr workload token-pool entitlement delete 68f0b1c2d3e4f5a60718293b
  dr workload token-pool entitlement delete 68b0c1d2e3f4a5b6c7d8e9f0 me --yes`,
		args:     cobra.RangeArgs(1, 2),
		objects:  1,
		yes:      "Skip the confirmation prompt.",
		noOutput: true,
		run: func(cmd *cobra.Command, ref idargs.Ref, rest []string, _ outputformat.OutputFormat) error {
			userID, err := resolveUser(rest[0])
			if err != nil {
				return err
			}

			return deleteAfterConfirm(cmd, ref, entitlementLabel(userID), "This revokes it on the pool and on its reservations.",
				func() error { return workload.DeleteTokenEntitlement(ref.ID, userID) },
				"Revoked the entitlements of user "+userID+" on the token pool of workload "+ref.ID)
		},
	}.command()
}
