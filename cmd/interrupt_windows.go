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

//go:build windows

package cmd

import "os"

// dieFromInterrupt terminates an interrupted process on Windows.
//
// Windows has no signal-style death to reproduce: Ctrl-C arrives as a console
// event, and there is no SIGINT to re-raise (syscall.Kill does not exist).
// Exit with 130, the conventional "killed by SIGINT" status, so scripts see
// the same code they would on Unix.
func dieFromInterrupt() {
	os.Exit(130) //nolint:forbidigo
}
