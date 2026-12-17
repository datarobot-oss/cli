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
	"errors"
	"fmt"
	"time"
)

// The token governance of an llm workload is part of its runtime:
// runtime.tokenGovernance is what was asked for, and
// runtime.resolvedTokenGovernance is the platform's measurement of the pool's
// size, read-only. Both are read from GET /workloads/{id}/settings/, which
// answers with the current proton's runtime, and the request is changed with
// a PATCH on the same route, which rolls the workload onto a new proton.

// OptimizeForThroughput is the one target the platform measures a pool for.
const OptimizeForThroughput = "throughput"

// TokenGovernance is runtime.tokenGovernance. OptimizeFor and Limits are
// exclusive: the pool's size is either measured or stated.
type TokenGovernance struct {
	Enabled     bool         `json:"enabled"`
	OptimizeFor *string      `json:"optimizeFor,omitempty"`
	Limits      *TokenLimits `json:"limits,omitempty"`
}

// TokenLimits are a pool's limits, stated instead of measured.
// MaxTokensPer1Minute is the one the platform requires.
type TokenLimits struct {
	MaxTokensPer1Minute   int64  `json:"maxTokensPer1Minute"`
	MaxRequestsPer1Minute *int64 `json:"maxRequestsPer1Minute,omitempty"`
	MaxTokensPer1Day      *int64 `json:"maxTokensPer1Day,omitempty"`
	MaxRequestsPer1Day    *int64 `json:"maxRequestsPer1Day,omitempty"`
	MaxRequestsInFlight   *int64 `json:"maxRequestsInFlight,omitempty"`
}

// The states runtime.resolvedTokenGovernance reports.
const (
	TokenGovernanceSizing = "sizing"
	TokenGovernanceReady  = "ready"
	TokenGovernanceFailed = "failed"
)

// ResolvedTokenGovernance is runtime.resolvedTokenGovernance: where the
// measurement of the pool's size is, and the size once it is there.
type ResolvedTokenGovernance struct {
	State                 string     `json:"state"`
	MaxTokensPer1Minute   *int64     `json:"maxTokensPer1Minute,omitempty"`
	MaxRequestsPer1Minute *int64     `json:"maxRequestsPer1Minute,omitempty"`
	MaxRequestsInFlight   *int64     `json:"maxRequestsInFlight,omitempty"`
	SaturationFound       *bool      `json:"saturationFound,omitempty"`
	Reason                *string    `json:"reason,omitempty"`
	StartedAt             *time.Time `json:"startedAt,omitempty"`
	FinishedAt            *time.Time `json:"finishedAt,omitempty"`
}

// RuntimeTokenGovernance is the token governance part of a runtime. Both
// fields are nil for a workload that never asked for it.
type RuntimeTokenGovernance struct {
	TokenGovernance         *TokenGovernance         `json:"tokenGovernance"`
	ResolvedTokenGovernance *ResolvedTokenGovernance `json:"resolvedTokenGovernance"`
}

// TokenGovernance reads the token governance off the runtime block.
func (s *WorkloadSettings) TokenGovernance() (*RuntimeTokenGovernance, error) {
	var out RuntimeTokenGovernance

	if len(s.Runtime) == 0 || string(s.Runtime) == "null" {
		return &out, nil
	}

	if err := json.Unmarshal(s.Runtime, &out); err != nil {
		return nil, fmt.Errorf("cannot read the runtime settings: %w", err)
	}

	return &out, nil
}

// WithTokenGovernance is the runtime to send for a token governance change:
// the block as the platform holds it, re-sent whole with tokenGovernance
// replaced, because the settings route reads a PATCH as the entire runtime
// (see WithReplicaCount). The platform's own answers are dropped on the way
// out, as WithReplicaCount drops resolvedBundle: resolvedTokenGovernance
// belongs to the proton that was measured, not to the one the change makes.
// Turning governance on leaves out the deprecated tokenGrid, which the
// platform refuses beside it and drops when a request omits it.
func (s *WorkloadSettings) WithTokenGovernance(spec TokenGovernance) (json.RawMessage, error) {
	var runtime map[string]any

	if err := json.Unmarshal(s.Runtime, &runtime); err != nil {
		return nil, fmt.Errorf("cannot read the runtime settings: %w", err)
	}

	if runtime == nil {
		return nil, errors.New("the workload has no runtime settings to change")
	}

	runtime["tokenGovernance"] = spec
	delete(runtime, "resolvedTokenGovernance")

	if spec.Enabled {
		delete(runtime, "tokenGrid")
	}

	groups, _ := runtime["containerGroups"].([]any)

	for _, raw := range groups {
		if g, ok := raw.(map[string]any); ok {
			delete(g, "resolvedBundle")
		}
	}

	if workers, ok := runtime["workers"].(map[string]any); ok {
		delete(workers, "resolvedBundle")
	}

	payload, err := json.Marshal(runtime)
	if err != nil {
		return nil, fmt.Errorf("cannot encode the runtime settings: %w", err)
	}

	return payload, nil
}
