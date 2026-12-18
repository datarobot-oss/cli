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

package idargs

import (
	"github.com/datarobot/cli/internal/workload/envflag"
	"github.com/spf13/cobra"
)

const (
	// EnvFlagName is the flag that selects an environment.
	EnvFlagName = envflag.FlagName

	// EnvVarName is the variable that selects an environment for CI.
	EnvVarName = envflag.VarName
)

// AddEnvFlag registers --env and binds DATAROBOT_CLI_WORKLOAD_ENV.
func AddEnvFlag(cmd *cobra.Command) { envflag.Add(cmd) }

// EnvFlag returns the environment the command was asked for, "" for the default.
func EnvFlag(cmd *cobra.Command) (string, error) { return envflag.Get(cmd) }

// EnvName is the envelope's environment: null for the default, the name
// otherwise, so a consumer tells "no environment" from an empty one.
func EnvName(env string) *string {
	if env == "" {
		return nil
	}

	return &env
}
