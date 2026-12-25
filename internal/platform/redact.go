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

package platform

import (
	"slices"
	"strings"
)

// Removed stands in for a value the export takes out, so a field the schema
// requires stays present.
const Removed = "[removed]"

// Redact returns a copy of report for a site whose reviewers check data before
// it leaves their network. It takes out what names the install or a person:
//
//   - the install address,
//   - the registry host of every image address,
//   - every section message, because a message can carry a host, an address,
//     or the body of a response, and
//   - the name of every environment the install does not publish to all users,
//     because a user chose it.
//
// The report it is given does not change.
func Redact(report Report) Report {
	out := report
	out.Server.CanonicalURL = ""
	out.Sections = make(map[string]Section, len(report.Sections))

	for name, section := range report.Sections {
		out.Sections[name] = redactSection(section)
	}

	return out
}

func redactSection(section Section) Section {
	if section.Message != "" {
		section.Message = Removed
	}

	if section.Data != nil {
		section.Data = section.Data.redact()
	}

	return section
}

// These payloads hold switches, limits and catalog names the install defines,
// and nothing a person chose or the install addresses itself by, so the
// export keeps each whole.
func (install Install) redact() SectionData { return install }

func (seats Seats) redact() SectionData { return seats }

func (limits Limits) redact() SectionData { return limits }

func (flags Entitlements) redact() SectionData { return flags }

func (bundles ResourceBundles) redact() SectionData { return bundles }

func (api WorkloadAPI) redact() SectionData { return api }

func (limits WorkloadShapeLimits) redact() SectionData { return limits }

func (envs ExecutionEnvironments) redact() SectionData {
	items := slices.Clone(envs.Items)

	for i := range items {
		if items[i].IsPublic == nil || !*items[i].IsPublic {
			items[i].Name = Removed
		}

		items[i].SourceDockerImageURI = stripImageHost(items[i].SourceDockerImageURI)
	}

	return ExecutionEnvironments{Items: items}
}

// stripImageHost removes the registry host and port from an image address and
// keeps the repository with its tag or digest. Like Docker, it reads the first
// path component as a host when it holds a dot or a colon (a name, an IPv4 or
// IPv6 address, or a port) or is "localhost". An address with a URL scheme
// always starts with a host.
func stripImageHost(uri string) string {
	rest, hadScheme := uri, false

	if _, after, ok := strings.Cut(uri, "://"); ok {
		rest, hadScheme = after, true
	}

	host, path, hasPath := strings.Cut(rest, "/")
	if hadScheme || (hasPath && isRegistryHost(host)) {
		return path
	}

	return rest
}

func isRegistryHost(component string) bool {
	return strings.ContainsAny(component, ".:") || component == "localhost"
}
