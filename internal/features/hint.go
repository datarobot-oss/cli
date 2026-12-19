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

package features

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// filteredAnnotationPrefix keys the parent-command annotations that remember
// which children a disabled gate filtered out. The records live on the tree
// rather than in a package-level map so trees built in parallel (tests) with
// different gate states never see each other's records.
const filteredAnnotationPrefix = "feature-gate-filtered:"

// RecordFiltered remembers on parent that child was filtered out by gate,
// under the child's name and every alias, so an invocation of any of them can
// be answered with a gate hint. Annotations are invisible to help and
// completion, so the child stays hidden.
func RecordFiltered(parent, child *cobra.Command, gate string) {
	if parent.Annotations == nil {
		parent.Annotations = make(map[string]string)
	}

	for _, name := range append([]string{child.Name()}, child.Aliases...) {
		parent.Annotations[filteredAnnotationPrefix+strings.ToLower(name)] = gate
	}
}

// FilteredGate returns the gate that filtered the child named token out of
// parent. Matching is case-insensitive because the CLI resolves commands
// case-insensitively.
func FilteredGate(parent *cobra.Command, token string) (string, bool) {
	gate, ok := parent.Annotations[filteredAnnotationPrefix+strings.ToLower(token)]

	return gate, ok
}

// GatedCommandError reports an invocation of a command hidden behind a
// disabled feature gate. It keeps the "unknown command" wording so scripts
// matching on it are unaffected, then names the env var that enables it.
type GatedCommandError struct {
	// Token is the command name as the user typed it.
	Token string

	// Path is the hidden command's path below the root, e.g. "enclave".
	Path string

	// Gate is the name of the disabled gate.
	Gate string
}

func (e *GatedCommandError) Error() string {
	return fmt.Sprintf("unknown command: %s\n\n%q is behind a feature gate. To enable it:\n  export %s=true",
		e.Token, e.Path, EnvVarName(e.Gate))
}

// GatedFeatureError reports the use of a flag or setting hidden behind a
// disabled feature gate, for a feature that is not a command of its own and so
// cannot be filtered out of the command tree. It names the env var that
// enables the feature, like GatedCommandError does for a command.
type GatedFeatureError struct {
	// Feature is what the user asked for, e.g. "dr auth login --oauth".
	Feature string

	// Gate is the name of the disabled gate.
	Gate string
}

func (e *GatedFeatureError) Error() string {
	return fmt.Sprintf("%s is behind a feature gate. To enable it:\n  export %s=true",
		e.Feature, EnvVarName(e.Gate))
}
