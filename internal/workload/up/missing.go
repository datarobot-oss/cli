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

package up

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/datarobot/cli/internal/workload/manifest"
)

// MissingChoice is what a person decided to do about a manifest whose
// workloadId is not on the install being used.
type MissingChoice int

const (
	// MissingReplace keeps the file and deploys a new workload into it, which
	// is what a run with nobody to ask does.
	MissingReplace MissingChoice = iota

	// MissingNewEnv leaves the file alone and creates a new environment file
	// from it, so the original binding still points at the install it came
	// from.
	MissingNewEnv

	// MissingCancel stops with nothing written.
	MissingCancel
)

// ErrEnvCreated reports that a new environment file was written and the deploy
// stopped, because the copy has credential references to finish first.
var ErrEnvCreated = errors.New("environment file created: nothing was deployed")

// lookAndResolve reads the live workload and, when the file's binding is not on
// this install, lets a person decide what to do about it.
func lookAndResolve(ctx context.Context, loaded Loaded, opts Options, early *Result) (Loaded, Live, error) {
	live, err := lookSettled(ctx, loaded.WorkloadID(), opts)
	if err != nil {
		return loaded, live, err
	}

	return resolveMissing(ctx, loaded, live, opts, early)
}

// resolveMissing offers the three ways out of a bound workload that this
// install does not have. It asks only when a person can answer and the run is
// not a preview: every other run keeps the behaviour of recreating the workload
// and naming the missing id in the plan.
func resolveMissing(ctx context.Context, loaded Loaded, live Live, opts Options, early *Result) (Loaded, Live, error) {
	if live.State != StateMissing || opts.DryRun || opts.ChooseMissing == nil {
		return loaded, live, nil
	}

	choice, name, err := opts.ChooseMissing(live.WorkloadID, filepath.Base(loaded.Path))
	if err != nil {
		return loaded, live, err
	}

	switch choice {
	case MissingCancel:
		return loaded, live, fmt.Errorf("%w: nothing was written", ErrDeclined)
	case MissingNewEnv:
		return newEnvironment(ctx, loaded, name, opts, early)
	case MissingReplace:
		return loaded, live, nil
	}

	return loaded, live, fmt.Errorf("unknown choice %d", choice)
}

// newEnvironment copies the file into a new environment and carries on in it.
func newEnvironment(ctx context.Context, loaded Loaded, name string, opts Options, early *Result) (Loaded, Live, error) {
	if err := manifest.ValidateEnv(name); err != nil || name == "" {
		return loaded, Live{}, fmt.Errorf("invalid environment name %q: use lowercase letters, digits, '-' or '_'", name)
	}

	dst := manifest.PathFor(loaded.ProjectDir, name)

	unfinished, err := manifest.CopyEnvironment(loaded.Path, dst)
	if err != nil {
		return loaded, Live{}, fmt.Errorf("cannot create %s: %w", filepath.Base(dst), err)
	}

	sayTo(opts.Stderr, "Created %s from %s; %s is untouched.\n", filepath.Base(dst), filepath.Base(loaded.Path), filepath.Base(loaded.Path))

	if unfinished > 0 {
		return loaded, Live{}, fmt.Errorf("%w: %d credential %s in %s must be created on this install first. Run "+
			"'dr workload config --env %s --sync-env%s', then 'dr workload up --env %s%s'",
			ErrEnvCreated, unfinished, refWord(unfinished), filepath.Base(dst), name, manifest.DirFlag(loaded.ProjectDir),
			name, manifest.DirFlag(loaded.ProjectDir))
	}

	moved, err := LoadEnv(loaded.ProjectDir, name)
	if err != nil {
		return loaded, Live{}, err
	}

	early.WorkloadID = ""

	live, err := lookSettled(ctx, "", opts)

	return moved, live, err
}

func refWord(n int) string {
	if n == 1 {
		return "reference"
	}

	return "references"
}

func sayTo(w io.Writer, format string, args ...any) {
	if w == nil {
		return
	}

	fmt.Fprintf(w, format, args...)
}
