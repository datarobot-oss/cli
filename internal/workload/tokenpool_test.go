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
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An llm runtime as GET /settings/ answers it: workers, a measured pool, and
// the platform's own answers beside what was asked for.
const llmRuntime = `{
  "workers": {"resourceBundles": ["gpu-l4"], "resolvedBundle": {"id": "gpu-l4"}},
  "recipe": {"id": "68b0c1d2e3f4a5b6c7d8e9f1"},
  "tokenGovernance": {"enabled": true, "optimizeFor": "throughput"},
  "resolvedTokenGovernance": {"state": "ready", "maxTokensPer1Minute": 120000,
    "maxRequestsPer1Minute": 160, "maxRequestsInFlight": 32, "saturationFound": true}
}`

func TestTokenGovernance_ReadsRequestAndMeasurement(t *testing.T) {
	s := WorkloadSettings{Runtime: json.RawMessage(llmRuntime)}

	got, err := s.TokenGovernance()
	require.NoError(t, err)

	require.NotNil(t, got.TokenGovernance)
	assert.True(t, got.TokenGovernance.Enabled)
	assert.Equal(t, OptimizeForThroughput, *got.TokenGovernance.OptimizeFor)
	assert.Nil(t, got.TokenGovernance.Limits)

	require.NotNil(t, got.ResolvedTokenGovernance)
	assert.Equal(t, TokenGovernanceReady, got.ResolvedTokenGovernance.State)
	assert.Equal(t, int64(120000), *got.ResolvedTokenGovernance.MaxTokensPer1Minute)
	assert.True(t, *got.ResolvedTokenGovernance.SaturationFound)
}

func TestTokenGovernance_AbsentIsNil(t *testing.T) {
	s := WorkloadSettings{Runtime: json.RawMessage(`{"containerGroups": []}`)}

	got, err := s.TokenGovernance()
	require.NoError(t, err)
	assert.Nil(t, got.TokenGovernance)
	assert.Nil(t, got.ResolvedTokenGovernance)
}

// The runtime goes back whole, with tokenGovernance replaced and the
// platform's own answers left out.
func TestWithTokenGovernance_ReplacesOnlyTheRequest(t *testing.T) {
	s := WorkloadSettings{Runtime: json.RawMessage(llmRuntime)}

	payload, err := s.WithTokenGovernance(TokenGovernance{
		Enabled: true,
		Limits:  &TokenLimits{MaxTokensPer1Minute: 60000},
	})
	require.NoError(t, err)

	assert.JSONEq(t, `{
	  "workers": {"resourceBundles": ["gpu-l4"]},
	  "recipe": {"id": "68b0c1d2e3f4a5b6c7d8e9f1"},
	  "tokenGovernance": {"enabled": true, "limits": {"maxTokensPer1Minute": 60000}}
	}`, string(payload))
}

func TestWithTokenGovernance_DropsResolvedBundleOfGroups(t *testing.T) {
	s := WorkloadSettings{Runtime: json.RawMessage(
		`{"containerGroups": [{"name": "default", "resourceBundles": ["b"], "resolvedBundle": {"id": "b"}}]}`)}

	payload, err := s.WithTokenGovernance(TokenGovernance{Enabled: false})
	require.NoError(t, err)

	assert.JSONEq(t, `{
	  "containerGroups": [{"name": "default", "resourceBundles": ["b"]}],
	  "tokenGovernance": {"enabled": false}
	}`, string(payload))
}

func TestWithTokenGovernance_RefusesNoRuntime(t *testing.T) {
	s := WorkloadSettings{Runtime: json.RawMessage(`null`)}

	_, err := s.WithTokenGovernance(TokenGovernance{Enabled: true})
	require.Error(t, err)
}

// Turning governance on moves the workload off the deprecated tokenGrid,
// which the platform refuses beside it; turning it off leaves tokenGrid be.
func TestWithTokenGovernance_TokenGrid(t *testing.T) {
	s := WorkloadSettings{Runtime: json.RawMessage(`{"tokenGrid": {"enabled": true, "tokensPerSecond": 500}}`)}

	on, err := s.WithTokenGovernance(TokenGovernance{Enabled: true})
	require.NoError(t, err)
	assert.JSONEq(t, `{"tokenGovernance": {"enabled": true}}`, string(on))

	off, err := s.WithTokenGovernance(TokenGovernance{Enabled: false})
	require.NoError(t, err)
	assert.JSONEq(t, `{"tokenGrid": {"enabled": true, "tokensPerSecond": 500},
	  "tokenGovernance": {"enabled": false}}`, string(off))
}
