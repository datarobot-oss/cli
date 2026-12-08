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

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/datarobot/cli/internal/cli"
	"github.com/datarobot/cli/tui"
)

// ReportError writes a user-facing "Error: ..." line for err to w, unless err is
// cli.ErrSilent — the sentinel meaning a command already printed its own message.
//
// RootCmd sets SilenceErrors so cobra never prints errors itself, which makes this
// the single place errors reach the user. Previously cobra was the only reporter,
// and every command setting SilenceErrors: true silently swallowed failures raised
// by the root PersistentPreRunE (config loading, TLS setup) that it never had a
// chance to print — a bad --ca-cert path exited 1 with no output at all (CFX-6924).
func ReportError(w io.Writer, err error) {
	if err == nil || errors.Is(err, cli.ErrSilent) {
		return
	}

	fmt.Fprintln(w, "Error:", err)
}

// Exit flushes any pending telemetry events then terminates the process with
// code. Call this from main (instead of os.Exit) when ExecuteContext returns
// an error, so that Amplitude events are delivered even though
// PersistentPostRunE is bypassed on the error path.
//
// The telemetry client is retrieved from productionFactory (set in
// PersistentPreRunE) at flush time. It will be nil only if the process exits
// before any command runs (e.g. a flag-parse failure), in which case there
// are no queued events to flush.
func Exit(code int) {
	if c := productionFactory.TelemetryClient(); c != nil {
		c.Flush(3 * time.Second)
	}

	// This is the only place in the codebase that should call os.Exit.
	os.Exit(code) //nolint:forbidigo
}

// WasInterrupted reports whether a run ended because the user pressed Ctrl-C,
// which reaches the process in one of two ways. A real SIGINT cancels the root
// context main.go built with signal.NotifyContext, so both the context and any
// error wrapping context.Canceled are evidence. Inside a TUI, bubbletea puts
// the terminal in raw mode, so Ctrl-C arrives as a keystroke instead of a
// signal and surfaces as tui.ErrInterrupted with the context still live.
//
// main uses this to pick the interrupt exit path over the ordinary failure
// exit, so shells and wrapper scripts can tell "cancelled" from "failed".
func WasInterrupted(ctx context.Context, err error) bool {
	return ctx.Err() != nil ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, tui.ErrInterrupted)
}

// ExitInterrupted flushes any pending telemetry events, then terminates the
// process the way an interrupted program should die: from the signal itself,
// not an ordinary exit. See dieFromInterrupt for the platform split.
//
// The flush is bounded (3s), which makes this the slowest part of the exit:
// telemetry is best-effort, never allowed to block the CLI, but a first
// Ctrl-C still gives the queued events their delivery attempt before the
// process dies.
//
// There is deliberately no "mash Ctrl-C to force-kill" escape hatch. Between
// the first SIGINT and the re-raise below, main.go's signal.NotifyContext
// handler is still installed, so every additional SIGINT is delivered to an
// already-cancelled context and does nothing — the exit takes the flush plus
// the re-raise grace (~4s worst case), then dies. Shortening that would mean
// dropping queued events mid-flight, which defeats the flush.
func ExitInterrupted() {
	if c := productionFactory.TelemetryClient(); c != nil {
		c.Flush(3 * time.Second)
	}

	dieFromInterrupt()
}
