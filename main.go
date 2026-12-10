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

package main

import (
	"context"
	"os"
	"os/signal"

	"github.com/datarobot/cli/cmd"
	"github.com/datarobot/cli/internal/log"
)

func main() {
	// Create a context that's canceled on interrupt signals
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, os.Kill)
	defer cancel()

	// Always stop loggers, whether the command succeeds or returns an error.
	// PersistentPostRunE is skipped by cobra on error, so we must ensure log.Stop
	// runs unconditionally here.
	defer log.Stop()

	err := cmd.ExecuteContext(ctx)

	log.Stop()

	// A Ctrl-C must not look like an ordinary failure. Dying from the signal
	// itself lets shells report $? = 130 and wrapper scripts tell "cancelled"
	// from "failed" — without this, a command that outlives its request
	// timeout (e.g. dr auth check against an unreachable endpoint) exits 1.
	if cmd.WasInterrupted(ctx, err) {
		cmd.ExitInterrupted()
	}

	if err != nil {
		// ExecuteContext already reported the error in the selected output format.
		cmd.Exit(1)
	}
}
