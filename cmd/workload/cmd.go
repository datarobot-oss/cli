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

package workload

import (
	"github.com/datarobot/cli/cmd/workload/config"
	"github.com/datarobot/cli/cmd/workload/create"
	"github.com/datarobot/cli/cmd/workload/del"
	"github.com/datarobot/cli/cmd/workload/diagnose"
	"github.com/datarobot/cli/cmd/workload/endpoint"
	"github.com/datarobot/cli/cmd/workload/events"
	"github.com/datarobot/cli/cmd/workload/get"
	"github.com/datarobot/cli/cmd/workload/list"
	"github.com/datarobot/cli/cmd/workload/logs"
	"github.com/datarobot/cli/cmd/workload/promote"
	"github.com/datarobot/cli/cmd/workload/settings"
	"github.com/datarobot/cli/cmd/workload/start"
	"github.com/datarobot/cli/cmd/workload/status"
	"github.com/datarobot/cli/cmd/workload/stop"
	"github.com/datarobot/cli/cmd/workload/tokenpool"
	"github.com/datarobot/cli/cmd/workload/up"
	"github.com/datarobot/cli/internal/cli"
	"github.com/spf13/cobra"
)

func Cmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "workload",
		Aliases: []string{"wl"},
		GroupID: "core",
		Short:   "🚀 Workload management commands",
		Long: `Workload management commands for your DataRobot applications.

Manage and monitor workloads in your deployment infrastructure.`,
	}

	// Registered through the adder so an alpha subcommand gated with
	// features.SetGate(c, features.GateWorkloadAlpha) stays out of help,
	// completion and dispatch until DATAROBOT_CLI_FEATURE_WORKLOAD_ALPHA=true.
	// token-pool is the one gated today.
	adder := &cli.CommandAdder{Command: cmd}
	adder.AddCommand(
		// Setup, and the one subcommand here that never calls the API: it
		// writes the committed .datarobot.yaml that `up` deploys from. Listed
		// apart from the verbs below so it does not read as one of them.
		config.Cmd(),

		// The workload itself is the primary resource: direct verbs, like
		// `dr pipeline create|get|...`.
		create.Cmd(),
		del.Cmd(),
		diagnose.Cmd(),
		endpoint.Cmd(),
		events.Cmd(),
		get.Cmd(),
		list.Cmd(),
		logs.Cmd(),
		promote.Cmd(),
		settings.Cmd(),
		start.Cmd(),
		status.Cmd(),
		stop.Cmd(),
		up.Cmd(),

		// Alpha: gated inside tokenpool.Cmd.
		tokenpool.Cmd(),
	)

	return cmd
}
