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

package manifest

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// ExpandEnv replaces environment variable references in the manifest's string
// values with what lookup returns, so a template can commit `$MEMORY_SPACE_ID`
// instead of an id that differs per deployment.
//
//   - $NAME and ${NAME} take the variable's value. An unset variable is an
//     error; one set to the empty string expands to it.
//   - ${NAME:-default} takes default when the variable is unset or empty.
//     default is literal text and cannot contain '}'.
//   - $$ is a literal '$'. A '$' not followed by a name or '{' stays as written.
//
// Keys are never expanded, and neither is workloadId: the CLI writes that one
// itself and other commands read it from the file as is.
//
// Only the parsed tree changes. The file on disk keeps its references, and
// writes such as WriteWorkloadID re-read it, so a value never lands in it.
// Every unset variable and malformed reference is reported in one
// *ValidationError, each with its line.
func (m *Manifest) ExpandEnv(lookup func(string) (string, bool)) error {
	e := &expander{lookup: lookup, seen: map[*yaml.Node]bool{}}

	for i := 0; i+1 < len(m.root.Content); i += 2 {
		key := m.root.Content[i].Value
		if key == keyWorkloadID {
			continue
		}

		e.walk(m.root.Content[i+1], key)
	}

	if len(e.errs) > 0 {
		return &ValidationError{File: m.fileLabel(), Errors: e.errs}
	}

	return nil
}

type expander struct {
	lookup func(string) (string, bool)
	// seen keeps a node an alias reaches twice from being expanded twice,
	// which would read the '$' a "$$" left behind as a new reference.
	seen map[*yaml.Node]bool
	errs []FieldError
}

func (e *expander) walk(node *yaml.Node, path string) {
	node = resolveAlias(node)
	if node == nil || e.seen[node] {
		return
	}

	e.seen[node] = true

	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			e.walk(node.Content[i+1], joinPath(path, node.Content[i].Value))
		}
	case yaml.SequenceNode:
		for i, item := range node.Content {
			e.walk(item, fmt.Sprintf("%s[%d]", path, i))
		}
	case yaml.ScalarNode:
		e.expandScalar(node, path)
	case yaml.DocumentNode, yaml.AliasNode:
		// Not reachable below the root mapping; listed for the exhaustive linter.
	}
}

func (e *expander) expandScalar(node *yaml.Node, path string) {
	if node.ShortTag() != "!!str" || !strings.Contains(node.Value, "$") {
		return
	}

	value, problems := expandString(node.Value, e.lookup)
	for _, msg := range problems {
		e.errs = append(e.errs, FieldError{Path: path, Line: node.Line, Msg: msg})
	}

	if len(problems) > 0 || value == node.Value {
		return
	}

	// Quoted, so a value such as "true" or "8080" still decodes as a string.
	node.Value = value
	node.Tag = "!!str"
	node.Style = yaml.DoubleQuotedStyle
}

// expandString expands the references in s. It returns the expanded text and
// one message per unset variable or malformed reference.
func expandString(s string, lookup func(string) (string, bool)) (string, []string) {
	var (
		out      strings.Builder
		problems []string
	)

	for i := 0; i < len(s); {
		if s[i] != '$' {
			out.WriteByte(s[i])
			i++

			continue
		}

		value, width, msg := expandAt(s[i:], lookup)
		if msg != "" {
			problems = append(problems, msg)
		}

		out.WriteString(value)

		i += width
	}

	return out.String(), problems
}

// expandAt expands the one reference rest starts with ('$' is rest[0]). It
// returns the replacement, how many bytes of rest it consumed, and a message
// when the reference is unset or malformed.
func expandAt(rest string, lookup func(string) (string, bool)) (string, int, string) {
	if len(rest) == 1 {
		return "$", 1, ""
	}

	switch next := rest[1]; {
	case next == '$':
		return "$", 2, ""
	case next == '{':
		end := strings.IndexByte(rest, '}')
		if end < 0 {
			return rest, len(rest), fmt.Sprintf("%q has a '${' with no closing '}'", rest)
		}

		value, msg := braced(rest[2:end], lookup)

		return value, end + 1, msg
	case isNameStart(next):
		end := 2
		for end < len(rest) && isNameChar(rest[end]) {
			end++
		}

		name := rest[1:end]

		value, ok := lookup(name)
		if !ok {
			return "", end, unsetMessage(name)
		}

		return value, end, ""
	default:
		return "$", 1, ""
	}
}

// braced resolves the inside of ${...}: NAME or NAME:-default.
func braced(ref string, lookup func(string) (string, bool)) (string, string) {
	name, fallback, hasDefault := strings.Cut(ref, ":-")

	if !isName(name) {
		return "", fmt.Sprintf("${%s} is not a variable reference: use ${NAME} or ${NAME:-default}", ref)
	}

	value, ok := lookup(name)

	switch {
	case hasDefault && value == "":
		return fallback, ""
	case !ok:
		return "", unsetMessage(name)
	default:
		return value, ""
	}
}

func unsetMessage(name string) string {
	return fmt.Sprintf("environment variable %s is not set: set it, or write ${%s:-} to allow it to be empty",
		name, name)
}

func isName(s string) bool {
	if s == "" || !isNameStart(s[0]) {
		return false
	}

	for i := 1; i < len(s); i++ {
		if !isNameChar(s[i]) {
			return false
		}
	}

	return true
}

func isNameStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isNameChar(c byte) bool {
	return isNameStart(c) || (c >= '0' && c <= '9')
}
