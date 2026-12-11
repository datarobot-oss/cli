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
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/drapi"
	"github.com/datarobot/cli/internal/workload/apiclient"
)

// The token governance of an llm workload, under /api/v2/workloads/{id}/tokenPool:
// the token pool that meters the workload's tokens, the reservations that keep
// part of it for named users, and the entitlements that let a user draw from
// it. The Workload API stores none of it; it validates a body and relays it to
// the workload's cluster, so these types carry what that cluster answers.
//
// Request bodies are maps rather than structs: a PATCH sends only the fields
// asked for, and some of those take an explicit null, which a struct with
// omitempty cannot tell apart from "not given".

// TokenPool is a pool's settings and what its cluster reports for it now.
//
// TokensPerMinute and ConcurrencySlots are a number or the string "auto", so
// they are decoded as any: a float64 or a string.
type TokenPool struct {
	Name              *string          `json:"name"`
	TokensPerMinute   any              `json:"tokensPerMinute"`
	RequestsPerMinute *int64           `json:"requestsPerMinute"`
	Objective         string           `json:"objective"`
	LatencyTargets    *LatencyTargets  `json:"latencyTargets"`
	ConcurrencySlots  any              `json:"concurrencySlots"`
	Sizing            *TokenPoolSizing `json:"sizing,omitempty"`
	Status            *TokenPoolStatus `json:"status,omitempty"`
}

// LatencyTargets are the pool's targets, in milliseconds, used when its
// objective is not throughput.
type LatencyTargets struct {
	TTFTMs *int64 `json:"ttftMs"`
	ITLMs  *int64 `json:"itlMs"`
}

// TokenPoolSizing says where the pool's size came from: estimate, calibration
// or manual.
type TokenPoolSizing struct {
	Source        string  `json:"source"`
	CalibrationID *string `json:"calibrationId"`
}

// TokenPoolStatus is what the cluster reports for the pool when it is read.
type TokenPoolStatus struct {
	Phase                   *string            `json:"phase"`
	CurrentCapacity         *TokenPoolCapacity `json:"currentCapacity"`
	ReservedTokensPerMinute *int64             `json:"reservedTokensPerMinute"`
}

// TokenPoolCapacity is the capacity the cluster reports the pool has now.
type TokenPoolCapacity struct {
	TokensPerSecond  *float64 `json:"tokensPerSecond"`
	ConcurrencySlots *int64   `json:"concurrencySlots"`
}

// TokenReservation keeps part of the pool's capacity for named users.
type TokenReservation struct {
	Name              string                   `json:"name"`
	Members           *TokenReservationMembers `json:"members"`
	TokensPerMinute   *int64                   `json:"tokensPerMinute"`
	RequestsPerMinute *int64                   `json:"requestsPerMinute"`
	Window            *TokenReservationWindow  `json:"window"`
	Phase             *string                  `json:"phase"`
	Reason            *string                  `json:"reason"`
	ChildPool         *string                  `json:"childPool"`
	BoundEntitlements *int64                   `json:"boundEntitlements"`
}

// TokenReservationMembers are the users a reservation keeps capacity for.
type TokenReservationMembers struct {
	UserIDs []string `json:"userIds"`
}

// TokenReservationWindow is when a reservation holds. A null start is from
// now, a null end until it is deleted.
type TokenReservationWindow struct {
	Start *string `json:"start"`
	End   *string `json:"end"`
}

// TokenEntitlement lets one user draw from the pool, or from one of its
// reservations.
type TokenEntitlement struct {
	UserID            string   `json:"userId"`
	Reservation       *string  `json:"reservation"`
	ServiceClass      string   `json:"serviceClass"`
	TokensPerMinute   *int64   `json:"tokensPerMinute"`
	Concurrency       *int64   `json:"concurrency"`
	RequestsPerMinute *int64   `json:"requestsPerMinute"`
	OverShareLimit    *float64 `json:"overShareLimit"`
	Phase             *string  `json:"phase"`
}

type tokenReservationList struct {
	Data []TokenReservation `json:"data"`
}

type tokenEntitlementList struct {
	Data []TokenEntitlement `json:"data"`
}

// tokenPoolURL is the pool's route with path appended, each element escaped
// so a reservation name or user id stays one path segment. The routes take no
// trailing slash.
func tokenPoolURL(workloadID string, path ...string) (string, error) {
	segments := make([]string, 0, 3+len(path))
	segments = append(segments, "/api/v2/workloads", escapeID(workloadID), "tokenPool")

	for _, p := range path {
		segments = append(segments, escapeID(p))
	}

	return config.GetEndpointURL(strings.Join(segments, "/"))
}

// GetTokenPool reads the workload's token pool.
func GetTokenPool(workloadID string) (*TokenPool, error) {
	return tokenPoolCall[TokenPool](http.MethodGet, "token pool", nil, workloadID)
}

// PutTokenPool creates the workload's token pool, or replaces its settings.
// A setting the body leaves out goes back to its default.
func PutTokenPool(workloadID string, body map[string]any) (*TokenPool, error) {
	return tokenPoolCall[TokenPool](http.MethodPut, "token pool", body, workloadID)
}

// UpdateTokenPool changes only the settings in body.
func UpdateTokenPool(workloadID string, body map[string]any) (*TokenPool, error) {
	return tokenPoolCall[TokenPool](http.MethodPatch, "token pool", body, workloadID)
}

// DeleteTokenPool deletes the pool, with its reservations and entitlements.
func DeleteTokenPool(workloadID string) error {
	_, err := tokenPoolCall[struct{}](http.MethodDelete, "token pool", nil, workloadID)

	return err
}

// AutoSizeTokenPool asks the workload's cluster to measure the workload with
// a benchmark and size the pool from the result. It answers at once, with the
// pool as it is when the run starts; the run itself happens on the cluster.
func AutoSizeTokenPool(workloadID string) (*TokenPool, error) {
	return tokenPoolCall[TokenPool](http.MethodPost, "token pool auto-size", map[string]any{}, workloadID, "autoSize")
}

// WaitForTokenPool reads the pool every interval until done says it has
// arrived or timeout passes, forgiving a few transient failures in a row as
// the workload waits do. The last pool read comes back with any error.
func WaitForTokenPool(
	ctx context.Context,
	workloadID string,
	interval, timeout time.Duration,
	done func(*TokenPool) bool,
) (*TokenPool, error) {
	return pollUntil(ctx, workloadID, GetTokenPool, interval, timeout, done, nil)
}

// ListTokenReservations reads the reservations on the pool.
func ListTokenReservations(workloadID string) ([]TokenReservation, error) {
	list, err := tokenPoolCall[tokenReservationList](http.MethodGet, "token reservations", nil, workloadID, "reservations")
	if err != nil {
		return nil, err
	}

	return list.Data, nil
}

// GetTokenReservation reads one reservation.
func GetTokenReservation(workloadID, name string) (*TokenReservation, error) {
	return tokenPoolCall[TokenReservation](http.MethodGet, "token reservation", nil, workloadID, "reservations", name)
}

// CreateTokenReservation creates a reservation from body.
func CreateTokenReservation(workloadID string, body map[string]any) (*TokenReservation, error) {
	return tokenPoolCall[TokenReservation](http.MethodPost, "token reservation", body, workloadID, "reservations")
}

// UpdateTokenReservation changes a reservation's window, the one thing about
// it that can change.
func UpdateTokenReservation(workloadID, name string, body map[string]any) (*TokenReservation, error) {
	return tokenPoolCall[TokenReservation](http.MethodPatch, "token reservation", body, workloadID, "reservations", name)
}

// DeleteTokenReservation deletes a reservation and its members' entitlements
// on it.
func DeleteTokenReservation(workloadID, name string) error {
	_, err := tokenPoolCall[struct{}](http.MethodDelete, "token reservation", nil, workloadID, "reservations", name)

	return err
}

// ListTokenEntitlements reads the entitlements the caller may see: all of
// them for whoever manages the workload, only their own for anyone else.
func ListTokenEntitlements(workloadID string) ([]TokenEntitlement, error) {
	list, err := tokenPoolCall[tokenEntitlementList](http.MethodGet, "token entitlements", nil, workloadID, "entitlements")
	if err != nil {
		return nil, err
	}

	return list.Data, nil
}

// GetTokenEntitlement reads one user's entitlement.
func GetTokenEntitlement(workloadID, userID string) (*TokenEntitlement, error) {
	return tokenPoolCall[TokenEntitlement](http.MethodGet, "token entitlement", nil, workloadID, "entitlements", userID)
}

// CreateTokenEntitlement creates an entitlement from body.
func CreateTokenEntitlement(workloadID string, body map[string]any) (*TokenEntitlement, error) {
	return tokenPoolCall[TokenEntitlement](http.MethodPost, "token entitlement", body, workloadID, "entitlements")
}

// UpdateTokenEntitlement changes only the fields in body.
func UpdateTokenEntitlement(workloadID, userID string, body map[string]any) (*TokenEntitlement, error) {
	return tokenPoolCall[TokenEntitlement](http.MethodPatch, "token entitlement", body, workloadID, "entitlements", userID)
}

// DeleteTokenEntitlement revokes the user's entitlements, on the pool and on
// its reservations.
func DeleteTokenEntitlement(workloadID, userID string) error {
	_, err := tokenPoolCall[struct{}](http.MethodDelete, "token entitlement", nil, workloadID, "entitlements", userID)

	return err
}

// tokenPoolCall sends one call to the route under tokenPool that path names
// and decodes the answer into a T. The Workload API's {"detail": ...} becomes
// the error's message. A delete decodes nothing: it answers 204.
func tokenPoolCall[T any](method, info string, body map[string]any, workloadID string, path ...string) (*T, error) {
	url, err := tokenPoolURL(workloadID, path...)
	if err != nil {
		return nil, err
	}

	var out T

	switch method {
	case http.MethodGet:
		err = drapi.GetJSON(url, info, &out)
	case http.MethodPost:
		err = drapi.PostJSON(url, info, body, &out)
	case http.MethodPut:
		err = drapi.PutJSON(url, info, body, &out)
	case http.MethodPatch:
		err = drapi.PatchJSON(url, info, body, &out)
	case http.MethodDelete:
		err = drapi.DeleteJSON(url, info, nil, nil)
	default:
		return nil, fmt.Errorf("token pool: unsupported method %s", method)
	}

	if err != nil {
		return nil, apiclient.LiftDetail(err)
	}

	return &out, nil
}
