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

// Package tokenpool implements `dr workload token-pool`: the token governance of an
// llm workload. A token pool meters the tokens the workload serves, a
// reservation keeps part of the pool for named users, and an entitlement lets
// one user draw from the pool or from a reservation.
package tokenpool

import (
	"github.com/datarobot/cli/internal/features"
	"github.com/spf13/cobra"
)

// accessHelp is what every leaf says about who may do what, because the
// Workload API answers a refusal with 404 and the reader has to know that to
// read one.
const accessHelp = `Reading needs a role on the workload: its owner sees every entitlement,
anyone else with access only their own. Only a system admin changes a pool,
its reservations or its entitlements. A caller who may not is answered as
if the object did not exist, with 404.`

func Cmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "token-pool",
		Aliases: []string{"pool"},
		Short:   "Manage the token pool of an llm workload.",
		Long: `Manage the token governance of an llm workload: the token pool that meters the
tokens it serves, the reservations that keep part of the pool for named
users, and the entitlements that let a user draw from the pool or from a
reservation.

The pool, its reservations and its entitlements live on the workload's
cluster, so each command reaches that cluster through the Workload API. A
workload that is not an llm workload has no pool (422), and one whose
cluster cannot be reached for it answers 409.

` + accessHelp,
	}

	// In alpha: the routes this calls are new on the server. Hidden from
	// help, completion and dispatch until DATAROBOT_CLI_FEATURE_WORKLOAD_ALPHA
	// is set.
	features.SetGate(cmd, features.GateWorkloadAlpha)

	cmd.AddCommand(
		getCmd(),
		setCmd(),
		updateCmd(),
		deleteCmd(),
		autoSizeCmd(),
		reservationCmd(),
		entitlementCmd(),
	)

	return cmd
}
