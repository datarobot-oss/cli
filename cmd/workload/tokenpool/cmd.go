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

// Package tokenpool implements `dr workload token-pool`: the token governance
// of an llm workload, a token pool its callers share. It is part of the
// workload's runtime (runtime.tokenGovernance), read and changed through the
// workload's settings route.
package tokenpool

import (
	"github.com/datarobot/cli/internal/features"
	"github.com/spf13/cobra"
)

// accessHelp is what every leaf says about who may do what.
const accessHelp = `Reading needs a role on the workload and changing it needs the owner role.
The platform answers a caller without one as if the workload did not exist,
with 404.`

func Cmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "token-pool",
		Aliases: []string{"pool"},
		Short:   "Manage the token governance of an llm workload.",
		Long: `Manage the token governance of an llm workload: a token pool its callers
share. The pool's limits are either stated (set) or measured by the
platform once the model serves (auto-size); disable turns governance off.

Token governance is part of the workload's runtime, runtime.tokenGovernance,
and the platform reports the measurement in runtime.resolvedTokenGovernance.
A change is a settings update: it rolls the workload onto new containers, as
'dr workload settings' does. Only an llm workload takes token governance,
and only on a cluster where it is enabled; the platform refuses it otherwise
with 422 and says why.

` + accessHelp,
	}

	// In alpha: the runtime fields this sets are new on the server. Hidden
	// from help, completion and dispatch until
	// DATAROBOT_CLI_FEATURE_WORKLOAD_ALPHA is set.
	features.SetGate(cmd, features.GateWorkloadAlpha)

	cmd.AddCommand(
		getCmd(),
		setCmd(),
		autoSizeCmd(),
		disableCmd(),
	)

	return cmd
}
