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

// Package llm implements `dr llm`: managing serving recipes (`dr llm recipe`),
// deploying a recipe as an llm workload, rolling it onto another recipe
// version, and chatting with it.
//
// `llm` used to be an alias of `dr llm-gateway`. Hidden `list` and `select`
// forward to that group so `dr llm list|select` keep working, and they are
// registered whatever the feature gate says; only the new commands are gated.
package llm

import (
	gatewaylist "github.com/datarobot/cli/cmd/llm-gateway/list"
	gatewayselect "github.com/datarobot/cli/cmd/llm-gateway/select"
	"github.com/datarobot/cli/cmd/llm/chat"
	"github.com/datarobot/cli/cmd/llm/deploy"
	"github.com/datarobot/cli/cmd/llm/recipe"
	"github.com/datarobot/cli/cmd/llm/rollout"
	"github.com/datarobot/cli/internal/cli"
	"github.com/datarobot/cli/internal/features"
	llmapi "github.com/datarobot/cli/internal/llm"
	"github.com/spf13/cobra"
)

func Cmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "llm",
		GroupID: "core",
		Short:   "🧠 Manage recipes and deploy and use the LLMs served from them",
		Long: `Deploy LLMs on the Dynamo operator from recipes, roll them onto new
recipe versions, and chat with them.

  dr llm recipe create qwen3-32b.vllm.yaml
  dr llm deploy --recipe <id> --name <name> --bundle <bundle-id> --wait
  dr llm chat <workload-id> "Hello"
  dr llm rollout <workload-id> --recipe-version 3 --wait

An LLM is a workload: follow and manage it with the 'dr workload' commands
(status, endpoint, logs, events, settings, diagnose, stop, start, delete).

Recipes are managed with 'dr llm recipe'. LLM serving needs the installation's
switch and the ENABLE_WORKLOAD_API_TOKEN_FACTORY feature flag on your user,
organization or group. The commands are shown when
DATAROBOT_CLI_FEATURE_WORKLOAD_API_LLM=true is set.

The LLM Gateway catalog is 'dr llm-gateway'; 'dr llm list' and
'dr llm select' still forward there.`,
		// Nothing to show until the gate is on: only the hidden forwards
		// are registered without it.
		Hidden: !features.Enabled(llmapi.Gate),
	}

	adder := &cli.CommandAdder{Command: cmd}
	adder.AddCommand(
		gated(recipe.Cmd()),
		gated(deploy.Cmd()),
		gated(rollout.Cmd()),
		gated(chat.Cmd()),
		forward(gatewaylist.Cmd()),
		forward(gatewayselect.Cmd()),
	)

	return cmd
}

func gated(c *cobra.Command) *cobra.Command {
	features.SetGate(c, llmapi.Gate)

	return c
}

// forward keeps a former `dr llm <verb>` (the llm-gateway alias) working
// without listing it under `dr llm`.
func forward(c *cobra.Command) *cobra.Command {
	c.Hidden = true

	return c
}
