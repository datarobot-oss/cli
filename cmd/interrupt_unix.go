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

//go:build !windows

package cmd

import (
	"os"
	"os/signal"
	"syscall"
	"time"
)

// dieFromInterrupt terminates an interrupted process by the signal itself.
//
// The "ideal" interrupt exit is not os.Exit(130): it is to clean up first, then
// re-raise SIGINT with the default handler restored, so the parent sees a real
// signal death (WIFSIGNALED; a shell reports $? = 130 on its own) and tools
// like bash, make, and CI can tell "interrupted" from "failed".
//
// signal.Reset undoes main.go's signal.NotifyContext (and any other Notify
// registration), so the re-raised SIGINT kills the process instead of looping
// back into the notify handler. Delivery is asynchronous, so the bounded sleep
// gives it time to land before the fallback exit runs — the fallback exists
// for cases where the re-raise is a no-op, e.g. running as a background job
// where the shell started the process with SIGINT inherited as ignored.
func dieFromInterrupt() {
	signal.Reset(os.Interrupt)

	_ = syscall.Kill(os.Getpid(), syscall.SIGINT)

	time.Sleep(time.Second)

	os.Exit(130) //nolint:forbidigo
}
