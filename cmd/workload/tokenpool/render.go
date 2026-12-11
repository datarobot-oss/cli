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

package tokenpool

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/lipgloss/table"
	"github.com/datarobot/cli/internal/outputformat"
	"github.com/datarobot/cli/internal/workload"
	"github.com/datarobot/cli/tui"
)

// JSON output is one document per command, the API's own object under one
// key, so a script reads the fields the API documents.
const (
	poolKey         = "tokenPool"
	reservationKey  = "reservation"
	reservationsKey = "reservations"
	entitlementKey  = "entitlement"
	entitlementsKey = "entitlements"
)

// newTable is the package's one table shape: rounded borders and bold
// headers, like every other listing in the CLI.
func newTable(headers ...string) *table.Table {
	cell := tui.BaseTextStyle.Padding(0, 1)
	header := cell.Bold(true)

	t := table.New().Headers(headers...).Border(lipgloss.RoundedBorder()).BorderStyle(tui.TableBorderStyle)

	return t.StyleFunc(func(row, _ int) lipgloss.Style {
		if row == table.HeaderRow {
			return header
		}

		return cell
	})
}

// fields prints one object as a two-column table, one row per field.
func fields(w io.Writer, rows [][2]string) {
	t := newTable("FIELD", "VALUE")

	for _, r := range rows {
		t.Row(r[0], r[1])
	}

	fmt.Fprintln(w, t.String())
}

func renderPool(w io.Writer, format outputformat.OutputFormat, pool *workload.TokenPool) error {
	if format == outputformat.OutputFormatJSON {
		return outputformat.PrintJSONEnvelope(w, poolKey, pool)
	}

	rows := [][2]string{
		{"name", valueCell(pool.Name)},
		{"tokensPerMinute", valueCell(pool.TokensPerMinute)},
		{"requestsPerMinute", valueCell(pool.RequestsPerMinute)},
		{"objective", valueCell(pool.Objective)},
		{"latencyTargets", latencyCell(pool.LatencyTargets)},
		{"concurrencySlots", valueCell(pool.ConcurrencySlots)},
	}

	if pool.Sizing != nil {
		rows = append(rows, [2]string{"sizing", valueCell(pool.Sizing.Source)})
	}

	if s := pool.Status; s != nil {
		rows = append(rows,
			[2]string{"phase", valueCell(s.Phase)},
			[2]string{"currentCapacity", capacityCell(s.CurrentCapacity)},
			[2]string{"reservedTokensPerMinute", valueCell(s.ReservedTokensPerMinute)})
	}

	fields(w, rows)

	return nil
}

func renderReservations(w io.Writer, format outputformat.OutputFormat, workloadID string, list []workload.TokenReservation) error {
	if format == outputformat.OutputFormatJSON {
		if list == nil {
			list = []workload.TokenReservation{}
		}

		return outputformat.PrintJSONEnvelope(w, reservationsKey, list)
	}

	if len(list) == 0 {
		fmt.Fprintln(w, "No reservations on the token pool of workload "+workloadID)

		return nil
	}

	t := newTable("NAME", "TOKENS/MIN", "REQUESTS/MIN", "START", "END", "MEMBERS", "PHASE", "BOUND")

	for _, r := range list {
		start, end := windowCells(r.Window)

		t.Row(r.Name, valueCell(r.TokensPerMinute), valueCell(r.RequestsPerMinute), start, end,
			strconv.Itoa(len(members(r))), valueCell(r.Phase), valueCell(r.BoundEntitlements))
	}

	fmt.Fprintln(w, t.String())

	return nil
}

func renderReservation(w io.Writer, format outputformat.OutputFormat, r *workload.TokenReservation) error {
	if format == outputformat.OutputFormatJSON {
		return outputformat.PrintJSONEnvelope(w, reservationKey, r)
	}

	start, end := windowCells(r.Window)

	fields(w, [][2]string{
		{"name", r.Name},
		{"members", listCell(members(*r))},
		{"tokensPerMinute", valueCell(r.TokensPerMinute)},
		{"requestsPerMinute", valueCell(r.RequestsPerMinute)},
		{"start", start},
		{"end", end},
		{"phase", valueCell(r.Phase)},
		{"reason", valueCell(r.Reason)},
		{"childPool", valueCell(r.ChildPool)},
		{"boundEntitlements", valueCell(r.BoundEntitlements)},
	})

	return nil
}

func renderEntitlements(w io.Writer, format outputformat.OutputFormat, workloadID string, list []workload.TokenEntitlement) error {
	if format == outputformat.OutputFormatJSON {
		if list == nil {
			list = []workload.TokenEntitlement{}
		}

		return outputformat.PrintJSONEnvelope(w, entitlementsKey, list)
	}

	if len(list) == 0 {
		fmt.Fprintln(w, "No entitlements you can see on the token pool of workload "+workloadID)

		return nil
	}

	t := newTable("USER", "RESERVATION", "CLASS", "TOKENS/MIN", "CONCURRENCY", "REQUESTS/MIN", "OVER-SHARE", "PHASE")

	for _, e := range list {
		t.Row(e.UserID, reservationCell(e.Reservation), valueCell(e.ServiceClass), valueCell(e.TokensPerMinute),
			defaultCell(e.Concurrency), defaultCell(e.RequestsPerMinute), defaultCell(e.OverShareLimit), valueCell(e.Phase))
	}

	fmt.Fprintln(w, t.String())

	return nil
}

func renderEntitlement(w io.Writer, format outputformat.OutputFormat, e *workload.TokenEntitlement) error {
	if format == outputformat.OutputFormatJSON {
		return outputformat.PrintJSONEnvelope(w, entitlementKey, e)
	}

	fields(w, [][2]string{
		{"userId", e.UserID},
		{"reservation", reservationCell(e.Reservation)},
		{"serviceClass", valueCell(e.ServiceClass)},
		{"tokensPerMinute", valueCell(e.TokensPerMinute)},
		{"concurrency", defaultCell(e.Concurrency)},
		{"requestsPerMinute", defaultCell(e.RequestsPerMinute)},
		{"overShareLimit", defaultCell(e.OverShareLimit)},
		{"phase", valueCell(e.Phase)},
	})

	return nil
}

// valueCell spells one API value: a number, a string such as auto, or none
// for null. It takes the decoded and the flag-built shapes alike, so `set`
// compares the pool there is with the body it would send in one spelling.
func valueCell(v any) string {
	v, missing, ok := deref(v)
	if !ok {
		return missing
	}

	switch x := v.(type) {
	case nil:
		return "none"
	case string:
		if x == "" {
			return "-"
		}

		return x
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	default:
		return fmt.Sprint(x)
	}
}

// deref unwraps the pointers a decoded field comes in. A nil one is spelled
// missing: - for text, none for a number.
func deref(v any) (value any, missing string, ok bool) {
	switch x := v.(type) {
	case *string:
		if x == nil {
			return nil, "-", false
		}

		return *x, "", true
	case *int64:
		if x == nil {
			return nil, "none", false
		}

		return *x, "", true
	case *float64:
		if x == nil {
			return nil, "none", false
		}

		return *x, "", true
	}

	return v, "", true
}

// defaultCell is an entitlement limit, where null means the cluster's
// default rather than no limit.
func defaultCell[T int64 | float64](v *T) string {
	if v == nil {
		return "default"
	}

	return valueCell(any(*v))
}

func latencyCell(l *workload.LatencyTargets) string {
	if l == nil {
		return "none"
	}

	return latencyString(l.TTFTMs, l.ITLMs)
}

// latencyFromBody spells the latencyTargets a request body carries the way
// latencyCell spells the pool's, so the two compare.
func latencyFromBody(v any) string {
	m, ok := v.(map[string]any)
	if !ok {
		return "none"
	}

	get := func(key string) *int64 {
		if n, ok := m[key].(int64); ok {
			return &n
		}

		return nil
	}

	return latencyString(get("ttftMs"), get("itlMs"))
}

func latencyString(ttft, itl *int64) string {
	var parts []string

	if ttft != nil {
		parts = append(parts, "ttft "+strconv.FormatInt(*ttft, 10)+"ms")
	}

	if itl != nil {
		parts = append(parts, "itl "+strconv.FormatInt(*itl, 10)+"ms")
	}

	if len(parts) == 0 {
		return "none"
	}

	return strings.Join(parts, ", ")
}

func capacityCell(c *workload.TokenPoolCapacity) string {
	if c == nil {
		return "-"
	}

	return valueCell(c.TokensPerSecond) + " tokens/s, " + valueCell(c.ConcurrencySlots) + " slots"
}

// windowCells spells a reservation's window, where a null start is now and a
// null end is until the reservation is deleted.
func windowCells(w *workload.TokenReservationWindow) (start, end string) {
	start, end = "now", "until deleted"

	if w == nil {
		return start, end
	}

	if w.Start != nil {
		start = *w.Start
	}

	if w.End != nil {
		end = *w.End
	}

	return start, end
}

func members(r workload.TokenReservation) []string {
	if r.Members == nil {
		return nil
	}

	return r.Members.UserIDs
}

func listCell(items []string) string {
	if len(items) == 0 {
		return "-"
	}

	return strings.Join(items, ", ")
}

// reservationCell is where an entitlement draws from: a reservation, or the
// pool itself.
func reservationCell(name *string) string {
	if name == nil || *name == "" {
		return "(pool)"
	}

	return *name
}
