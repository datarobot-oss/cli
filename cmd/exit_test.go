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
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/datarobot/cli/internal/cli"
	"github.com/datarobot/cli/tui"
	"github.com/stretchr/testify/assert"
)

func TestReportError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "nil error prints nothing",
			err:  nil,
			want: "",
		},
		{
			name: "ErrSilent prints nothing because the command already reported it",
			err:  cli.ErrSilent,
			want: "",
		},
		{
			name: "an error wrapping ErrSilent is still silent",
			err:  fmt.Errorf("auth check: %w", cli.ErrSilent),
			want: "",
		},
		{
			name: "an ordinary error is reported",
			err:  errors.New("boom"),
			want: "Error: boom\n",
		},
		{
			name: "a TLS setup failure from the root PersistentPreRunE is reported",
			err:  errors.New(`apply tls options: reading CA cert "C:\nope.pem": no such file or directory`),
			want: "Error: apply tls options: reading CA cert \"C:\\nope.pem\": no such file or directory\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var buf bytes.Buffer

			ReportError(&buf, tt.err)

			assert.Equal(t, tt.want, buf.String())
		})
	}
}

// TestRootSilencesErrorsForSingleReporting locks in the contract that makes
// executeRoot the only error reporter. If cobra were allowed to print too, errors
// raised by the root PersistentPreRunE would either double-print or, for commands
// setting SilenceErrors: true, disappear entirely (CFX-6924).
func TestRootSilencesErrorsForSingleReporting(t *testing.T) {
	t.Parallel()

	assert.True(t, RootCmd.SilenceErrors,
		"RootCmd.SilenceErrors must stay true so executeRoot is the single error reporter")
}

// Ctrl-C reaches the process in one of two ways — a real SIGINT that cancels
// main.go's root context, or, inside a raw-mode TUI, a keystroke that surfaces
// as tui.ErrInterrupted with the context still live. Both must read as an
// interrupt so main can die from the signal instead of exiting 1; nothing
// else may.
func TestWasInterrupted(t *testing.T) {
	t.Parallel()

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	// Wrap both interrupt signatures the way real code does, through
	// fmt.Errorf chains and RunE return paths.
	wrappedCanceled := fmt.Errorf("auth check: %w", context.Canceled)
	wrappedTUI := fmt.Errorf("dr workload up: %w", tui.ErrInterrupted)

	tests := []struct {
		name string
		ctx  context.Context
		err  error
		want bool
	}{
		{
			name: "a clean run is not an interrupt",
			ctx:  context.Background(),
			err:  nil,
			want: false,
		},
		{
			name: "an ordinary failure is not an interrupt",
			ctx:  context.Background(),
			err:  errors.New("boom"),
			want: false,
		},
		{
			name: "a cancelled root context is an interrupt even on success",
			ctx:  cancelledCtx,
			err:  nil,
			want: true,
		},
		{
			name: "an error wrapping context.Canceled is an interrupt",
			ctx:  context.Background(),
			err:  wrappedCanceled,
			want: true,
		},
		{
			name: "a TUI keystroke interrupt is an interrupt",
			ctx:  context.Background(),
			err:  tui.ErrInterrupted,
			want: true,
		},
		{
			name: "a wrapped TUI keystroke interrupt is an interrupt",
			ctx:  context.Background(),
			err:  wrappedTUI,
			want: true,
		},
		{
			name: "a deadline is a timeout, not an interrupt",
			ctx:  context.Background(),
			err:  context.DeadlineExceeded,
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			assert.Equal(t, tt.want, WasInterrupted(tt.ctx, tt.err))
		})
	}
}
