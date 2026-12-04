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
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/datarobot/cli/cmd/workload/internal/idargs"
	"github.com/datarobot/cli/internal/auth"
	"github.com/datarobot/cli/internal/drapi"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/datarobot/cli/internal/telemetry"
	"github.com/datarobot/cli/tui"
	"github.com/spf13/cobra"
)

// me stands for the caller's own user id wherever a user id is taken.
const me = "me"

// targetHelp is the paragraph the leaves that name a reservation or a user
// append, because two positionals of which the first is optional are read by
// how many there are.
const targetHelp = `The workload id may be left out in a project directory, as above: with one
argument, it is the reservation or user, and the workload comes from
.datarobot.yaml.`

// resolveUser turns "me" into the caller's own user id, read from the
// account the CLI is authenticated as. Any other value is passed on as given:
// the server checks its shape.
func resolveUser(user string) (string, error) {
	user = strings.TrimSpace(user)
	if user == "" {
		return "", errors.New("the user id is empty. Pass a user id, or me")
	}

	if user != me {
		return user, nil
	}

	info, err := telemetry.GetAccountInfo()
	if err != nil {
		return "", fmt.Errorf("cannot look up your own user id for %q: %w", me, err)
	}

	return info.UID, nil
}

// explain says what a refusal from the Token Grid routes means. They answer
// 404 not only for a missing object but for a caller without a role on the
// workload, and for any change from a caller who is not a system admin, so a
// bare "not found" would send the reader looking for the wrong thing. Other
// statuses carry the server's own sentence, which says enough.
func explain(ref idargs.Ref, err error, what string, change bool) error {
	who := "or you have no role on that workload"
	if change {
		who = "or you are not a system admin, the only role that can change it"
	}

	return explainWho(ref, err, what, who)
}

// explainWho is explain with the caller-side reading of a 404 spelled out.
func explainWho(ref idargs.Ref, err error, what, who string) error {
	var httpErr *drapi.HTTPError
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound {
		return ref.Wrap(err)
	}

	return fmt.Errorf("%s not found on workload %s%s, %s: %w", what, ref.ID, ref.SpecifiedIn(), who, err)
}

// confirmDelete asks before a delete, the way `dr workload delete` does: the
// environment variable stands in for --yes only for a workload named on the
// command line, never for one read from a manifest. A decline is (false, nil).
func confirmDelete(cmd *cobra.Command, ref idargs.Ref, what, consequence string) (bool, error) {
	env := idargs.EnvMayConsent
	if ref.FromManifest() {
		env = idargs.EnvMayNotConsent
	}

	return idargs.Confirm(cmd, idargs.Prompt("Delete "+what+" of", ref, consequence), env)
}

// errNothingToUpdate refuses an update with no setting, which would send a
// PATCH that changes nothing.
var errNothingToUpdate = errors.New("nothing to update: pass at least one setting, such as --tokens-per-minute")

// needsAChange refuses an update body with nothing in it.
func needsAChange(body map[string]any, err error) error {
	if err == nil && len(body) == 0 {
		return errNothingToUpdate
	}

	return err
}

// deleteAfterConfirm asks, deletes with del, and says done on stdout. A
// decline is no error.
func deleteAfterConfirm(cmd *cobra.Command, ref idargs.Ref, what, consequence string, del func() error, done string) error {
	confirmed, err := confirmDelete(cmd, ref, what, consequence)
	if err != nil || !confirmed {
		return err
	}

	if err := del(); err != nil {
		return explain(ref, err, what, true)
	}

	fmt.Fprintln(cmd.OutOrStdout(), tui.BaseTextStyle.Render(done))

	return nil
}

// leaf is what one token-pool leaf adds to the shape they all share: the
// optional workload id resolved, --dir, authentication, telemetry, and
// --output-format unless it prints a sentence rather than a document.
type leaf struct {
	use, short, long string
	args             cobra.PositionalArgs
	// objects is how many trailing arguments name something on the workload;
	// an argument before them is the workload id. split replaces it for a
	// leaf whose count of them varies.
	objects int
	split   func(args []string) (lead, rest []string)
	// yes is the usage of --yes, empty for a leaf that never asks.
	yes      string
	noOutput bool
	// check runs before the workload is resolved, so a bad flag is refused
	// before a manifest is read and is not reported as a missing one.
	check func(cmd *cobra.Command) error
	run   func(cmd *cobra.Command, ref idargs.Ref, rest []string, format outputformat.OutputFormat) error
}

func (l leaf) command() *cobra.Command {
	var (
		format outputformat.OutputFormat
		ref    idargs.Ref
	)

	cmd := &cobra.Command{
		Use:          l.use,
		Short:        l.short,
		Long:         l.long,
		Args:         l.args,
		PreRunE:      auth.EnsureAuthenticatedE,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			format = outputformat.GetFormat(cmd)

			if l.check != nil {
				if err := l.check(cmd); err != nil {
					return err
				}
			}

			lead, rest := l.splitArgs(args)

			var err error

			if ref, err = idargs.Resolve(cmd, lead); err != nil {
				return err
			}

			return l.run(cmd, ref, rest, format)
		},
	}

	var tracked *outputformat.OutputFormat

	if !l.noOutput {
		outputformat.AddFlag(cmd, &format)

		tracked = &format
	}

	idargs.AddDirFlag(cmd)

	if l.yes != "" {
		idargs.AddYesFlag(cmd, l.yes)
	}

	// A run that fails before the workload is resolved reports the id typed,
	// never a reservation name or a user id in its place.
	telemetry.TrackWith(cmd, func(_ *cobra.Command, args []string) map[string]any {
		lead, _ := l.splitArgs(args)

		props := map[string]any{
			"workload_id":        idargs.TelemetryID(ref, lead),
			"workload_id_source": ref.Source,
		}

		if tracked != nil {
			props["output_format"] = string(*tracked)
		}

		return props
	})

	return cmd
}

// splitArgs separates the workload id, if one was given, from the arguments
// that name something on it.
func (l leaf) splitArgs(args []string) (lead, rest []string) {
	if l.split != nil {
		return l.split(args)
	}

	n := max(len(args)-l.objects, 0)

	return args[:n], args[n:]
}

// setting is one flag that becomes one field of a request body.
type setting struct {
	flag  string
	key   string
	parse func() (any, error)
}

// collect builds a request body from the settings whose flag was given, and
// only those: a PATCH then changes nothing else, and a create or a PUT leaves
// the rest to the API's defaults.
func collect(cmd *cobra.Command, settings []setting) (map[string]any, error) {
	body := map[string]any{}

	for _, s := range settings {
		if !cmd.Flags().Changed(s.flag) {
			continue
		}

		v, err := s.parse()
		if err != nil {
			return nil, err
		}

		body[s.key] = v
	}

	return body, nil
}

// positive checks an integer flag is above zero.
func positive(flag string, n int64) (any, error) {
	if n <= 0 {
		return nil, fmt.Errorf("--%s %d: want a whole number above zero", flag, n)
	}

	return n, nil
}

// parseOr reads a whole number above zero, or the word that stands for one of
// the API's string values ("auto") or for null ("none", "default"). Null is
// returned as a nil any, which encodes as JSON null.
func parseOr(flag, value, word string, wordValue any) (any, error) {
	if strings.TrimSpace(value) == word {
		return wordValue, nil
	}

	n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil || n <= 0 {
		return nil, fmt.Errorf("--%s %q: want a whole number above zero, or %s", flag, value, word)
	}

	return n, nil
}

// parseChoice checks value against the values the API accepts, so a typo is
// refused before anything is sent.
func parseChoice(flag, value string, choices ...string) (any, error) {
	if !slices.Contains(choices, value) {
		return nil, fmt.Errorf("--%s %q: want one of %s", flag, value, strings.Join(choices, ", "))
	}

	return value, nil
}

// parseTime checks a window bound is a timestamp with a UTC offset, which the
// API requires, and passes it on as given.
func parseTime(flag, value string) (string, error) {
	if _, err := time.Parse(time.RFC3339, value); err != nil {
		return "", fmt.Errorf("--%s %q: want an RFC 3339 timestamp with a UTC offset, such as 2026-01-02T15:04:05Z",
			flag, value)
	}

	return value, nil
}
