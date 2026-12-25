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
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/datarobot/cli/internal/workload/wapi"
)

// MissingChoice is what a person decided to do about a manifest whose
// workloadId the install does not have.
type MissingChoice int

const (
	// MissingCancel stops with nothing written.
	MissingCancel MissingChoice = iota

	// MissingReplace deploys a new workload and writes its id into the same
	// file, which is what a run with nobody to ask does.
	MissingReplace

	// MissingNewEnv copies the file into a new environment and leaves the
	// original bound.
	MissingNewEnv
)

// ErrEnvCreated reports that a new environment file was written and nothing was
// deployed, because the copy has credential references to finish first.
var ErrEnvCreated = errors.New("environment file created, nothing was deployed")

// resolveMissing asks what to do when the install does not have the file's
// workload, and returns the manifest the run goes on with. It runs before
// --sync-env, so a file the answer leaves alone is not edited.
func (o Options) resolveMissing(loaded Loaded) (Loaded, error) {
	id := loaded.WorkloadID()
	if o.ChooseMissing == nil || o.DryRun || id == "" {
		return loaded, nil
	}

	_, err := getWorkloadDocFn(id)

	switch {
	case err == nil:
		return loaded, nil
	case !isNotFound(err):
		return loaded, fmt.Errorf("cannot read workload %s: %w", id, err)
	}

	choice, env := o.ChooseMissing(id, loaded.Path)

	switch choice {
	case MissingReplace:
		return loaded, nil
	case MissingNewEnv:
		return newEnvironment(loaded, env, o.Stderr)
	case MissingCancel:
	}

	return loaded, fmt.Errorf("%w: nothing was written", ErrDeclined)
}

// newEnvironment copies the manifest into env's file and loads the copy. A copy
// with credential references comes back as ErrEnvCreated.
func newEnvironment(loaded Loaded, env string, stderr io.Writer) (Loaded, error) {
	if env == "" {
		return loaded, errors.New("the new environment needs an environment name")
	}

	if err := manifest.ValidateEnv(env); err != nil {
		return loaded, err
	}

	from := filepath.Base(loaded.Path)
	target := wapi.Target{Dir: loaded.Target.Dir, Env: env}
	to := manifest.FileNameFor(env)
	flags := manifest.DirFlag(target.Dir) + manifest.EnvFlag(env)

	unfinished, err := manifest.CopyEnvironment(loaded.Path, manifest.PathFor(target.Dir, env))
	if errors.Is(err, manifest.ErrExists) {
		return loaded, fmt.Errorf("cannot create %s: %w. To deploy that environment, run 'dr workload up%s'", to, err, flags)
	}

	if err != nil {
		return loaded, fmt.Errorf("cannot create %s: %w", to, err)
	}

	if stderr != nil {
		fmt.Fprintf(stderr, "Created %s from %s; %s is unchanged.\n", to, from, from)
	}

	if unfinished > 0 {
		return loaded, fmt.Errorf("%w: %d credential %s in %s %s a credential on this install. Run "+
			"'dr workload config --sync-env%s', then 'dr workload up%s'",
			ErrEnvCreated, unfinished, plural(unfinished, "reference", "references"), to,
			plural(unfinished, "needs", "need"), flags, flags)
	}

	return Load(target)
}
