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

package up

import (
	"io"
	"slices"
	"strings"

	"github.com/datarobot/cli/internal/workload/manifest"
)

// Drift is what differs between two manifests, apart from the ids each install
// issues for itself.
type Drift struct {
	rows []DiffRow
}

// CompareManifests reads the manifests at from and to and reports how to
// differs from from. Both are compiled first, so two spellings of one value
// match. $VAR is not expanded, and neither file has to be ready to deploy.
func CompareManifests(from, to string) (Drift, error) {
	before, err := comparableDoc(from)
	if err != nil {
		return Drift{}, err
	}

	after, err := comparableDoc(to)
	if err != nil {
		return Drift{}, err
	}

	var rows []DiffRow

	for _, row := range DiffRows(after, before) {
		if row.Changed {
			rows = append(rows, row)
		}
	}

	// The walk only visits what its first side names, so what only from holds
	// takes a second walk the other way.
	var removed []DiffRow

	for _, row := range DiffRows(before, after) {
		if row.Absent {
			removed = append(removed, DiffRow{Path: row.Path, Have: row.Want, Changed: true, Removed: true})
		}
	}

	// An emptied list comes out of the first walk as one row for the whole list,
	// beside the second walk's row for each entry. The entry rows say it all.
	rows = slices.DeleteFunc(rows, func(list DiffRow) bool {
		return slices.ContainsFunc(removed, func(entry DiffRow) bool {
			return strings.HasPrefix(entry.Path, list.Path+"[")
		})
	})
	rows = append(rows, removed...)

	slices.SortStableFunc(rows, func(a, b DiffRow) int { return strings.Compare(a.Path, b.Path) })

	return Drift{rows: rows}, nil
}

// Empty reports that the two manifests agree.
func (d Drift) Empty() bool {
	return len(d.rows) == 0
}

// Render writes the drift as -/+ lines, with environment variable values
// withheld as the deploy plan withholds them.
func (d Drift) Render(w io.Writer) error {
	return renderUnified(w, appendLeafLines(nil, d.rows), redactedPath)
}

// Changes is the drift for a JSON document. Block is the top-level manifest key
// the path sits under, such as "artifact", "runtime" or "name".
func (d Drift) Changes() []ChangeJSON {
	out := make([]ChangeJSON, 0, len(d.rows))

	for _, row := range d.rows {
		c := changeJSON(row)
		c.Block, _, _ = strings.Cut(row.Path, ".")
		out = append(out, c)
	}

	return out
}

func comparableDoc(path string) (map[string]any, error) {
	m, err := manifest.Load(path)
	if err != nil {
		return nil, err
	}

	compiled, err := m.Compile()
	if err != nil {
		return nil, err
	}

	doc, err := compiled.Comparable()
	if err != nil {
		return nil, err
	}

	artifact, _ := doc["artifact"].(map[string]any)
	hoistArtifactType(artifact)

	return doc, nil
}
