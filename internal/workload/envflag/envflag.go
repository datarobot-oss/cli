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

// Package envflag is the --env flag and DATAROBOT_CLI_WORKLOAD_ENV variable shared by
// every command that works on one environment of a project.
package envflag

import (
	"fmt"

	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/spf13/cobra"
)

const (
	// FlagName is the flag that selects an environment.
	FlagName = "env"

	// VarName is the variable that selects an environment for CI, where the
	// flag is awkward to thread through every step.
	VarName = "DATAROBOT_CLI_WORKLOAD_ENV"

	// key is the viper key the variable is bound to. It is never listed in
	// config.PersistableKeys, so a selection cannot leak into drconfig.yaml.
	key = "workload-env"
)

// Add registers --env and binds DATAROBOT_CLI_WORKLOAD_ENV. The flag is read straight
// from cobra, never bound to viper, so it stays transient.
func Add(cmd *cobra.Command) {
	cmd.Flags().String(FlagName, "",
		"Environment: use .datarobot.<name>.yaml and that environment's own state instead of .datarobot.yaml. "+
			"Also set with "+VarName+".")

	_ = viperx.BindEnv(key, VarName)
}

// AddPersistent registers --env on a parent command, so every subcommand takes
// it. It does not bind DATAROBOT_CLI_WORKLOAD_ENV: a command that edits files
// reads the flag alone, through GetFlag, so a variable set for workload
// commands never redirects its writes.
func AddPersistent(cmd *cobra.Command) {
	cmd.PersistentFlags().String(FlagName, "",
		"Environment: use .env.<name> instead of .env, falling back to .env when .env.<name> does not exist.")
}

// Get returns the environment the command was asked for, "" for the default.
// The flag wins over the variable, and an invalid name is refused here, before
// any command touches the disk.
func Get(cmd *cobra.Command) (string, error) {
	env, err := cmd.Flags().GetString(FlagName)
	if err != nil {
		return "", fmt.Errorf("cannot read --%s: %w", FlagName, err)
	}

	if env == "" {
		env = viperx.GetString(key)
	}

	if err := manifest.ValidateEnv(env); err != nil {
		return "", err
	}

	return env, nil
}

// GetFlag is Get for a command that ignores DATAROBOT_CLI_WORKLOAD_ENV.
func GetFlag(cmd *cobra.Command) (string, error) {
	env, err := cmd.Flags().GetString(FlagName)
	if err != nil {
		return "", fmt.Errorf("cannot read --%s: %w", FlagName, err)
	}

	if err := manifest.ValidateEnv(env); err != nil {
		return "", err
	}

	return env, nil
}
