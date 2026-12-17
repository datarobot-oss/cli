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

package rollout

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/datarobot/cli/cmd/internal/pollflags"
	"github.com/datarobot/cli/cmd/workload/internal/idargs"
	"github.com/datarobot/cli/internal/misc/reader"
	"github.com/datarobot/cli/internal/workload"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const id = "68b0c1d2e3f4a5b6c7d8e9f0"

func command(t *testing.T, yes bool) (*cobra.Command, *bytes.Buffer) {
	t.Helper()
	t.Setenv(reader.NonInteractiveEnv, "")

	cmd := &cobra.Command{Use: "change"}
	idargs.AddYesFlag(cmd, "skip")

	if yes {
		require.NoError(t, cmd.Flags().Set("yes", "true"))
	}

	var errOut bytes.Buffer

	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&errOut)
	cmd.SetContext(context.Background())

	return cmd, &errOut
}

func TestConfirm(t *testing.T) {
	cases := []struct {
		name      string
		yes       bool
		guard     error
		want      bool
		wantErrIs error
		wantErr   string
	}{
		{"agreed, nothing in flight", true, nil, true, nil, ""},
		{"no answer", false, nil, false, nil, "confirmation required"},
		{
			"in flight", true, fmt.Errorf("workload %s: %w", id, workload.ErrReplacementInFlight), false,
			workload.ErrReplacementInFlight, "",
		},
		{"guard failed", true, errors.New("boom"), false, nil, "cannot check for a rollout in flight: boom"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd, _ := command(t, tc.yes)

			guarded := false
			got, err := Confirm(cmd, idargs.Ref{ID: id}, "go? [y/N] ", func(string) error {
				guarded = true

				return tc.guard
			})

			assert.Equal(t, tc.want, got)

			switch {
			case tc.wantErrIs != nil:
				require.ErrorIs(t, err, tc.wantErrIs)
			case tc.wantErr != "":
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
			default:
				require.NoError(t, err)
			}

			assert.Equal(t, tc.yes, guarded, "the guard runs only once the change is agreed")
		})
	}
}

func TestWait(t *testing.T) {
	started := &workload.Replacement{ID: "rep-1", Status: "submitted"}
	errFailed := errors.New("named failure")

	cases := []struct {
		name       string
		quiet      bool
		repStatus  string
		repErr     error
		wlErr      error
		wantErr    string
		wantErrIs  error
		wantStderr []string
	}{
		{
			name: "completed", repStatus: workload.ReplacementStatusCompleted,
			wantStderr: []string{"Replacement rep-1: completed", "Waiting for workload " + id + " to run on the new things"},
		},
		{name: "quiet under JSON", quiet: true, repStatus: workload.ReplacementStatusCompleted},
		{
			name: "replacement failed", repStatus: workload.ReplacementStatusFailed, repErr: errors.New("ended failed"),
			wantErrIs: errFailed,
		},
		{name: "replacement wait timed out", repStatus: "running", repErr: errors.New("timed out"), wantErr: "timed out"},
		{
			name: "workload never served", repStatus: workload.ReplacementStatusCompleted, wlErr: errors.New("not serving"),
			wantErr: "not serving",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmd, errOut := command(t, true)

			var budget time.Duration

			final, err := Wait(cmd, Follow{
				Ref:     idargs.Ref{ID: id},
				Started: started,
				Poll:    pollflags.Set{Wait: true, Interval: time.Second, Timeout: time.Hour},
				Quiet:   tc.quiet,
				Onto:    "things",
				Failed: func(final *workload.Replacement, err error) error {
					assert.Equal(t, workload.ReplacementStatusFailed, final.Status)

					return errFailed
				},
				WaitReplacement: func(_ context.Context, _ string, s *workload.Replacement, _, _ time.Duration,
					onTick func(*workload.Replacement),
				) (*workload.Replacement, error) {
					r := *s
					r.Status = tc.repStatus

					onTick(&r)
					onTick(&r)

					return &r, tc.repErr
				},
				WaitWorkload: func(_ context.Context, _ string, cond workload.Serving, _, timeout time.Duration,
					_ func(*workload.Workload),
				) (*workload.Workload, error) {
					assert.True(t, cond.AwaitDrain)

					budget = timeout

					return &workload.Workload{}, tc.wlErr
				},
			})

			switch {
			case tc.wantErrIs != nil:
				require.ErrorIs(t, err, tc.wantErrIs)
				assert.Nil(t, final)
			case tc.wantErr != "":
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				assert.Nil(t, final)
			default:
				require.NoError(t, err)
				require.NotNil(t, final)
				assert.Equal(t, tc.repStatus, final.Status)
				assert.Greater(t, budget, 59*time.Minute, "the second wait gets what the first left")
			}

			if tc.quiet {
				assert.Empty(t, errOut.String())
			}

			for _, want := range tc.wantStderr {
				assert.Contains(t, errOut.String(), want)
			}

			assert.LessOrEqual(t, bytes.Count(errOut.Bytes(), []byte("Replacement rep-1")), 1,
				"a status is reported once, not on every tick")
		})
	}
}

// --poll-timeout bounds the whole --wait: the second wait gets what the
// first left, floored so a spent budget still buys one look.
func TestBudgetLeft(t *testing.T) {
	cases := []struct {
		name  string
		spent time.Duration
		want  time.Duration
	}{
		{"some left", 10 * time.Minute, 20 * time.Minute},
		{"all spent", 40 * time.Minute, MinPollBudget},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.InDelta(t, tc.want, BudgetLeft(30*time.Minute, time.Now().Add(-tc.spent)), float64(time.Second))
		})
	}
}
