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

package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/datarobot/cli/internal/fsutil"
	"github.com/datarobot/cli/internal/log"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

// PersistableKeys is the allowlist of viper keys that may be written back to
// drconfig.yaml. Any key not in this set is intentionally NOT persisted, even
// if it is currently set in the live viper config (e.g. transient flags such
// as --yes, --verbose, --force-interactive).
//
// To add a new persistable key, add it here. Keys may use viper dotted-path
// notation (e.g. "pulumi.config.passphrase") for nested values, but the
// current callers all use flat top-level keys.
var PersistableKeys = map[string]struct{}{
	DataRobotURL:               {},
	DataRobotAPIKey:            {},
	APIConsumerTrackingEnabled: {},
	"ssl_verify":               {},
	"pulumi_config_passphrase": {},
	"ca-cert":                  {},
	DefaultLLMID:               {},
	OAuthClientIDKey:           {},
	OAuthTokenEndpointKey:      {},
	OAuthRefreshTokenKey:       {},
	OAuthExpiryKey:             {},
}

// UpdateConfigFile writes only the allowlisted keys from viper back to the
// drconfig.yaml file on disk, preserving any other fields and comments that
// already exist in the file but are not currently tracked by viper.
//
// This replaces direct calls to viper.WriteConfig(), which would otherwise
// serialize the entire viper.AllSettings() map -- including transient command
// flags such as --yes that should never be persisted.
//
// The keys argument optionally restricts the write to a subset of the
// allowlist. If keys is empty, all allowlisted keys currently set in viper
// are written. Any key passed in that is not in the allowlist is ignored.
func UpdateConfigFile(keys ...string) error {
	return updateConfigFile(profileDestPath, keys)
}

// updateConfigFile is UpdateConfigFile with destPath choosing the YAML path
// each key is written to.
func updateConfigFile(destPath func(node *yaml.Node, key string) string, keys []string) error {
	if err := CreateConfigFileDirIfNotExists(); err != nil {
		return err
	}

	configFile, err := resolveConfigFilePath()
	if err != nil {
		return err
	}

	rootNode, err := readYAMLNode(configFile)
	if err != nil {
		return err
	}

	applyAllowedKeysToNode(rootNode, keys, destPath)

	return writeYAMLNode(configFile, rootNode)
}

// writeYAMLNode marshals rootNode (wrapped as a document, preserving its
// comments and structure) back to path and re-tightens the file mode. Shared
// by UpdateConfigFile and DeleteProfile so every persistence path keeps the
// same safe-write behavior.
func writeYAMLNode(path string, rootNode *yaml.Node) error {
	docNode := &yaml.Node{
		Kind:    yaml.DocumentNode,
		Content: []*yaml.Node{rootNode},
	}

	out, err := yaml.Marshal(docNode)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	// Atomic rename, not a truncate-in-place write: this file holds every
	// profile's token, and a crash or full disk mid-write must never leave it
	// empty or cut off. The temp file is created 0600 and fsynced before the
	// rename, and the existing file's mode is preserved across the rename
	// (the chmod below re-tightens it on every path).
	if err := fsutil.AtomicWriteFile(path, out); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	// os.WriteFile only applies its perm argument when it creates the file, so a
	// config left at 0644 by an earlier CLI version would keep the API token
	// world-readable forever. Tighten it explicitly on every write.
	//
	// Best effort: on Windows os.Chmod only toggles the read-only bit, and a config
	// owned by another user is not ours to re-permission. Neither case should fail
	// the write, so log and carry on.
	if err := os.Chmod(path, configFileMode); err != nil {
		log.Debugf("Could not set %s to %#o: %v", path, configFileMode, err)
	}

	return nil
}

// defaultConfigFilePath joins the default config directory with the config
// file name. resolveConfigFilePath, CreateConfigFileDirIfNotExists and
// CompletionConfigPath share it so the default location is spelled once.
func defaultConfigFilePath() (string, error) {
	dir, err := GetConfigDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(dir, configFileName), nil
}

// resolveConfigFilePath returns the active drconfig.yaml path, falling back
// to the default location if viper has not yet recorded a config file used.
func resolveConfigFilePath() (string, error) {
	if configFile := viper.ConfigFileUsed(); configFile != "" {
		return configFile, nil
	}

	return defaultConfigFilePath()
}

// ConfigFilePath returns the absolute path of the drconfig.yaml the CLI is
// currently using. Save announcements after successful login/set-url writes
// use it to name the file the data actually landed in, so the notice must be
// absolute even when the config was pointed at a relative path.
func ConfigFilePath() (string, error) {
	configFile, err := resolveConfigFilePath()
	if err != nil {
		return "", err
	}

	// Abs fails only when the working directory cannot be determined, which
	// is worth reporting rather than silently downgrading to a relative path.
	return filepath.Abs(configFile)
}

// readYAMLNode reads a YAML file into a *yaml.Node, preserving comments and
// structure. If the file does not exist or is empty, an empty map node is returned.
// Returns the root mapping node (unwrapping the document node if necessary).
//
// A multi-document stream is refused, not truncated: the editor below decodes
// only a stream's first document, so silently accepting one would make the
// next rewrite discard every later document. One read and one decode serve
// both the guard and the edit, so there is no check-then-edit gap either.
func readYAMLNode(path string) (*yaml.Node, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}, nil
		}

		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	if len(data) == 0 {
		return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}, nil
	}

	node, err := decodeYAMLNode(data)
	if err != nil {
		return nil, err
	}

	return node, nil
}

// decodeYAMLNode decodes the first document of data into its root node,
// unwrapping the document node if present, and treats an empty stream as an
// empty mapping. A second document is an error: every caller edits and
// rewrites the file, which would silently drop the later documents.
func decodeYAMLNode(data []byte) (*yaml.Node, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))

	doc := &yaml.Node{}

	err := decoder.Decode(doc)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}

	var extra yaml.Node

	err = decoder.Decode(&extra)
	if !errors.Is(err, io.EOF) {
		if err != nil {
			return nil, fmt.Errorf("failed to parse config file: %w", err)
		}

		return nil, errors.New("config file contains more than one YAML document; refusing to edit it because a rewrite would discard the later documents")
	}

	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		return doc.Content[0], nil
	}

	if doc.Kind == 0 {
		return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}, nil
	}

	return doc, nil
}

// applyAllowedKeysToNode updates keys in a yaml.Node, preserving comments
// and non-allowlisted keys. It navigates to nested keys using dotted notation
// (e.g. "foo.bar.baz").
func applyAllowedKeysToNode(node *yaml.Node, keys []string, destPath func(node *yaml.Node, key string) string) {
	for _, key := range candidateKeys(node, keys) {
		if _, ok := PersistableKeys[key]; !ok {
			continue
		}

		if !viper.IsSet(key) {
			continue
		}

		// applyProfile and ClearCredentials set OAuth keys to "" in memory;
		// on disk an absent key means the same, so the file keeps its shape.
		if slices.Contains(OAuthKeys, key) && viper.GetString(key) == "" {
			deleteKeyInNode(node, destPath(node, key))

			continue
		}

		setNestedKeyInNode(node, destPath(node, key), viper.Get(key))
	}
}

// deleteKeyInNode removes a dotted key from a mapping node, if present.
func deleteKeyInNode(node *yaml.Node, key string) {
	parts := strings.Split(key, ".")

	for _, part := range parts[:len(parts)-1] {
		node = mappingValueNode(node, part)
	}

	if node == nil || node.Kind != yaml.MappingNode {
		return
	}

	last := parts[len(parts)-1]

	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == last {
			node.Content = append(node.Content[:i], node.Content[i+2:]...)

			return
		}
	}
}

// candidateKeys expands the keys UpdateConfigFile should consider writing.
// Explicit keys always pass through unchanged.
//
// For a bare sweep (keys is empty) with no profile active, every allowlisted
// key is a candidate, as before.
//
// For a bare sweep with a profile active, a profile-scoped key is a candidate
// only when it belongs to the profile rather than being inherited (see
// profileOwnsKey). Without this, the sweep would copy every inherited
// top-level value (including endpoint and token belonging to a *different*
// instance) down into the profile and permanently fork it. Global
// (non-profile-scoped) keys sweep as usual.
func candidateKeys(node *yaml.Node, keys []string) []string {
	if len(keys) > 0 {
		return keys
	}

	candidates := make([]string, 0, len(PersistableKeys))

	activeProfile := ActiveProfile()

	for key := range PersistableKeys {
		_, scoped := ProfileScopedKeys[key]

		if scoped && activeProfile != "" && !profileOwnsKey(node, activeProfile, key) {
			continue
		}

		candidates = append(candidates, key)
	}

	return candidates
}

// profileOwnsKey reports whether a bare sweep should write key into the active
// profile's section. Ownership is resolved against node -- the config file as
// it currently exists on disk -- rather than against the process-global viper
// instance, whose profiles map is a snapshot from startup and so never sees a
// section an earlier UpdateConfigFile call in the same process just created.
//
// A key is owned when the profile's section already defines it, or when the
// live viper value differs from the default profile's on-disk value, which
// means a flag or environment variable overrode what would otherwise have been
// inherited (e.g. `dr --profile onprem --ca-cert ... auth login`).
func profileOwnsKey(node *yaml.Node, profile, key string) bool {
	section := mappingValueNode(profilesMappingNode(node), profileSectionName(node, profile))
	if mappingValueNode(section, key) != nil {
		return true
	}

	inherited := ""
	if valNode := mappingValueNode(node, key); valNode != nil {
		inherited = valNode.Value
	}

	return fmt.Sprintf("%v", viper.Get(key)) != inherited
}

// profileDestPath returns the YAML path a persistable key should be written
// to: the key itself for the default profile, or profiles.<name>.<key> when
// a named profile is active and the key is profile-scoped. PersistableKeys
// is always matched against the logical key, never against this path.
func profileDestPath(node *yaml.Node, key string) string {
	name := ActiveProfile()
	if name == "" {
		return key
	}

	if _, scoped := ProfileScopedKeys[key]; !scoped {
		return key
	}

	return profilesKey + "." + profileSectionName(node, name) + "." + key
}

func profileSectionName(node *yaml.Node, name string) string {
	profilesNode := profilesMappingNode(node)
	if profilesNode == nil {
		return name
	}

	return existingProfileName(profilesNode, name)
}

func profilesMappingNode(node *yaml.Node) *yaml.Node {
	profilesNode := mappingValueNode(node, profilesKey)
	if profilesNode == nil || profilesNode.Kind != yaml.MappingNode {
		return nil
	}

	return profilesNode
}

// mappingValueNode returns the value node for key in a mapping node, or nil.
func mappingValueNode(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}

	for i := 0; i < len(node.Content)-1; i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}

	return nil
}

func existingProfileName(profilesNode *yaml.Node, name string) string {
	for i := 0; i < len(profilesNode.Content)-1; i += 2 {
		sectionKey := profilesNode.Content[i]
		if sectionKey.Value == name {
			return name
		}

		if sectionKey.Value == "" {
			continue
		}

		if NormalizeProfileName(sectionKey.Value) == name {
			return sectionKey.Value
		}
	}

	return name
}

// Note: Keys NOT in candidates are preserved as-is from the existing node.
// This is intentional to preserve custom fields written by users or other tools.

// setNestedKeyInNode sets a value at a dotted-path key in a yaml.Node,
// creating intermediate nodes as needed. Comments on existing keys are preserved.
func setNestedKeyInNode(node *yaml.Node, key string, value interface{}) {
	parts := strings.Split(key, ".")

	for i, part := range parts {
		if node.Kind != yaml.MappingNode {
			node.Kind = yaml.MappingNode
			node.Tag = "!!map"
			node.Content = []*yaml.Node{}
		}

		keyNode, valNode := findOrCreateKeyInNode(node, part)

		if i == len(parts)-1 {
			encodeValueToNode(valNode, value)
			return
		}

		if valNode.Kind != yaml.MappingNode {
			valNode.Kind = yaml.MappingNode
			valNode.Tag = "!!map"
			valNode.Content = []*yaml.Node{}
		}

		node = valNode
		_ = keyNode
	}
}

// findOrCreateKeyInNode finds or creates a key in a mapping node, returning
// both the key and value nodes. If the key exists, its existing value node
// is returned (preserving any comments on that node). If the key doesn't exist,
// a new entry is created.
func findOrCreateKeyInNode(node *yaml.Node, key string) (*yaml.Node, *yaml.Node) {
	if node.Content == nil {
		node.Content = []*yaml.Node{}
	}

	for i := 0; i < len(node.Content); i += 2 {
		if i+1 >= len(node.Content) {
			break
		}

		keyNode := node.Content[i]
		if keyNode.Value == key {
			return keyNode, node.Content[i+1]
		}
	}

	keyNode := &yaml.Node{Kind: yaml.ScalarNode, Value: key}
	valNode := &yaml.Node{Kind: yaml.ScalarNode}

	node.Content = append(node.Content, keyNode, valNode)

	return keyNode, valNode
}

// encodeValueToNode encodes a Go value into a yaml.Node, handling common types.
func encodeValueToNode(node *yaml.Node, value interface{}) {
	switch v := value.(type) {
	case string:
		node.Kind = yaml.ScalarNode
		node.Tag = "!!str"
		node.Value = v

	case int, int32, int64:
		node.Kind = yaml.ScalarNode
		node.Tag = "!!int"
		node.Value = fmt.Sprintf("%v", v)

	case float32, float64:
		node.Kind = yaml.ScalarNode
		node.Tag = "!!float"
		node.Value = fmt.Sprintf("%v", v)

	case bool:
		node.Kind = yaml.ScalarNode
		node.Tag = "!!bool"

		if v {
			node.Value = "true"
		} else {
			node.Value = "false"
		}

	case nil:
		node.Kind = yaml.ScalarNode
		node.Tag = "!!null"
		node.Value = ""

	default:
		encoded, err := yaml.Marshal(v)
		if err != nil {
			node.Kind = yaml.ScalarNode
			node.Value = fmt.Sprintf("%v", v)

			return
		}

		tempNode := &yaml.Node{}

		if err := yaml.Unmarshal(encoded, tempNode); err != nil {
			node.Kind = yaml.ScalarNode
			node.Value = fmt.Sprintf("%v", v)

			return
		}

		*node = *tempNode
	}
}
