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

// root_helpers.go contains standalone helpers used by RootFactory that would
// cause import cycles if they lived inside root_factory.go:
//
//   - showFirstRunAnimation: displays the one-time DataRobot logo animation on
//     a user's first CLI invocation. Injected into the factory as AnimationFunc
//     so tests can replace it with a no-op.
//   - setUnknownArgGuards: walks the command tree after registration and installs
//     an Args validator + RunE on every pure-parent command so unrecognised
//     positional arguments produce a clear error instead of silently showing help.
//     A token naming a feature-gated command gets a hint naming the gate.
package cmd

import (
	"fmt"
	"os"
	"strings"

	"github.com/datarobot/cli/internal/features"
	"github.com/datarobot/cli/internal/log"
	"github.com/datarobot/cli/internal/misc/reader"
	"github.com/datarobot/cli/internal/state"
	"github.com/datarobot/cli/tui"
	"github.com/spf13/cobra"
)

// showFirstRunAnimation displays the animated DataRobot logo inline (no
// alt-screen) on the very first CLI invocation, so the final settled frame
// remains in normal terminal scrollback and whatever runs next continues
// directly below it instead of hard-cutting from a full-screen takeover.
//
// It checks global state to avoid showing the animation more than once, only
// runs in interactive terminals, and is skipped entirely under automation
// (e.g. tools like expect that attach a real pty and would otherwise see
// animation frames mixed into output they are pattern-matching).
func showFirstRunAnimation() {
	if reader.IsNonInteractive() {
		return
	}

	if !state.IsFirstRun() {
		return
	}

	// Only show the animation when stdout is a terminal (not piped or redirected).
	fi, err := os.Stdout.Stat()
	if err != nil || (fi.Mode()&os.ModeCharDevice) == 0 {
		return
	}

	m := tui.NewLogoAnimationModel()

	_, _ = tui.Run(m)

	state.MarkAnimationShown()
}

// setUnknownArgGuards walks the command tree and installs a RunE + Args
// validator on every pure-parent command (has subcommands, no Run/RunE, no
// explicit Args set).
//
// Cobra checks !Runnable() before ValidateArgs, so a non-runnable parent
// silently shows help for any arg. Making the command runnable lets Args fire
// first and return a clear error; the RunE fallback shows help when no args
// are given.
func setUnknownArgGuards(root *cobra.Command) {
	for _, cmd := range root.Commands() {
		setUnknownArgGuards(cmd)
	}

	if !root.HasSubCommands() {
		return
	}

	if root.Args != nil || root.RunE != nil || root.Run != nil {
		return
	}

	root.Args = rejectUnknownCommand

	root.RunE = func(cmd *cobra.Command, _ []string) error {
		return cmd.Help()
	}
}

// rejectUnknownCommand is the Args validator for pure-parent commands. A
// token naming a child that a disabled feature gate filtered out gets a hint
// with the enable env var; any other token gets the plain "unknown command".
func rejectUnknownCommand(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}

	if hint := gatedCommandHint(cmd, args[0]); hint != nil {
		return hint
	}

	return fmt.Errorf("unknown command: %s", args[0])
}

// gateHintOnFlagError is the root FlagErrorFunc, inherited by every command.
// Cobra parses flags before Args runs, so `dr enclave list --foo` fails on the
// flag first; this swaps that error for the gate hint when the first
// positional token names a filtered command.
func gateHintOnFlagError(cmd *cobra.Command, err error) error {
	args := cmd.Flags().Args()
	if len(args) == 0 {
		return err
	}

	if hint := gatedCommandHint(cmd, args[0]); hint != nil {
		return hint
	}

	return err
}

// gatedCommandHint returns a *features.GatedCommandError when token names a
// child of cmd that a disabled gate filtered out, or nil otherwise.
func gatedCommandHint(cmd *cobra.Command, token string) error {
	gate, ok := features.FilteredGate(cmd, token)
	if !ok {
		return nil
	}

	// The hint says what to do, so the full usage block would only bury it.
	cmd.SilenceUsage = true

	return &features.GatedCommandError{
		Token: token,
		Path:  strings.TrimSpace(strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()) + " " + token),
		Gate:  gate,
	}
}

// parseLeadingGlobalFlags parses only the root-level flags that appear before
// the first positional argument. Plugin discovery happens before Cobra command
// resolution, so this pre-pass is what lets a command like
// `dr --plugin-discovery-timeout=0s plugin-name` disable discovery before the
// plugin command would otherwise need to be registered.
func parseLeadingGlobalFlags(root *cobra.Command, args []string) {
	leading := leadingGlobalFlagArgs(root, args)
	if len(leading) == 0 {
		return
	}

	// Malformed flags must still be reported by Cobra's real parse path, where
	// usage and error handling are consistent. This pre-pass only seeds flag
	// values needed before discovery, so log and continue on parse failures.
	if err := root.ParseFlags(leading); err != nil {
		log.Debug("Failed to pre-parse leading global flags", "error", err)
	}
}

// leadingGlobalFlagArgs mirrors the small part of Cobra's Traverse parser that
// collects root flags before the first positional token. Cobra itself cannot be
// reused here because it only calls ParseFlags after a child command matches,
// and plugin commands are not children until discovery has already run.
func leadingGlobalFlagArgs(root *cobra.Command, args []string) []string {
	var leading []string

	for i := 0; i < len(args); i++ {
		arg := args[i]

		if arg == "--" {
			return leading
		}

		if isLongFlagArg(arg) {
			leading = append(leading, arg)

			if longFlagConsumesValue(root, arg) && i+1 < len(args) {
				i++
				leading = append(leading, args[i])
			}

			continue
		}

		if isShortFlagArg(arg) {
			leading = append(leading, arg)

			if shortFlagConsumesValue(root, arg) && i+1 < len(args) {
				i++
				leading = append(leading, args[i])
			}

			continue
		}

		return leading
	}

	return leading
}

func isLongFlagArg(arg string) bool {
	return strings.HasPrefix(arg, "--")
}

func isShortFlagArg(arg string) bool {
	return strings.HasPrefix(arg, "-") && arg != "-"
}

func longFlagConsumesValue(root *cobra.Command, arg string) bool {
	if strings.Contains(arg, "=") {
		return false
	}

	name := strings.TrimPrefix(arg, "--")
	flag := root.PersistentFlags().Lookup(name)

	return flag != nil && flag.NoOptDefVal == ""
}

func shortFlagConsumesValue(root *cobra.Command, arg string) bool {
	if len(arg) != 2 {
		return false
	}

	flag := root.PersistentFlags().ShorthandLookup(arg[1:])

	return flag != nil && flag.NoOptDefVal == ""
}
