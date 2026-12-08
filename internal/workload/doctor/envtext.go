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

package doctor

import (
	"regexp"

	core "github.com/datarobot/cli/internal/doctor"
)

// artifactCodeCmd matches the sync-state commands a remedy tells the reader to
// run, up to the word that names the command.
var artifactCodeCmd = regexp.MustCompile(`dr artifact code (init|doctor|sync|versions|checkout)`)

// WithEnv makes the commands a message tells the reader to run act on env, by
// putting --env after the command name. "" is the default environment and
// leaves the text as it is. The remedies are written once for the default
// environment, so this is the one place that scopes them, rather than every
// string knowing about environments.
func WithEnv(text, env string) string {
	if env == "" {
		return text
	}

	return artifactCodeCmd.ReplaceAllString(text, "$0 --env "+env)
}

// ResultsForEnv scopes the remedies of a report's results to env.
func ResultsForEnv(results []core.Result, env string) []core.Result {
	if env == "" {
		return results
	}

	scoped := make([]core.Result, len(results))

	for i, res := range results {
		res.Remedy = WithEnv(res.Remedy, env)
		res.Summary = WithEnv(res.Summary, env)
		scoped[i] = res
	}

	return scoped
}

// ActionsForEnv scopes the reasons of a repair's actions to env.
func ActionsForEnv(actions *[]core.Action, env string) *[]core.Action {
	if env == "" || actions == nil {
		return actions
	}

	scoped := make([]core.Action, len(*actions))

	for i, action := range *actions {
		action.Reason = WithEnv(action.Reason, env)
		scoped[i] = action
	}

	return &scoped
}
