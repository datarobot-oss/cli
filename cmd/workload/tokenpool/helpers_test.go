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
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/datarobot/cli/internal/config"
	"github.com/datarobot/cli/internal/config/viperx"
	"github.com/datarobot/cli/internal/misc/reader"
	"github.com/datarobot/cli/internal/testutil"
	"github.com/datarobot/cli/internal/workload/manifest"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

const (
	wl     = "68b0c1d2e3f4a5b6c7d8e9f0"
	selfID = "68f0b1c2d3e4f5a60718293b"
	other  = "68f0b1c2d3e4f5a60718293c"
	base   = "/api/v2/workloads/" + wl + "/tokenPool"
)

// answer is what the fake API replies to one route.
type answer struct {
	status int
	body   string
}

// request is one call the fake API received. body is nil for a request
// without one.
type request struct {
	method string
	path   string
	body   any
}

// fakeAPI answers "METHOD /path" routes and records every call. A route it
// was not given fails the test, so nothing reaches a real tenant.
type fakeAPI struct {
	mu    sync.Mutex
	calls []request
	seen  map[string]int
}

func (f *fakeAPI) requests() []request {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]request(nil), f.calls...)
}

// sent returns the calls other than the account lookup that resolves me.
func (f *fakeAPI) sent() []request {
	var out []request

	for _, r := range f.requests() {
		if r.path != "/api/v2/account/info/" {
			out = append(out, r)
		}
	}

	return out
}

// serve stands up the fake API with the CLI's endpoint pointed at it, auth
// stubbed out, and the account lookup answering selfID.
func serve(t *testing.T, routes map[string]answer) *fakeAPI {
	t.Helper()

	return serveSeq(t, routes, nil)
}

// serveSeq is serve with routes whose answer changes from call to call: the
// nth call to a route in seq gets its nth answer, the last one repeated.
func serveSeq(t *testing.T, routes map[string]answer, seq map[string][]answer) *fakeAPI {
	t.Helper()

	f := &fakeAPI{seen: map[string]int{}}

	all := map[string]answer{"GET /api/v2/account/info/": {http.StatusOK, `{"uid":"` + selfID + `"}`}}
	for k, v := range routes {
		all[k] = v
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)

		var body any

		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				t.Errorf("%s %s: body is not JSON: %s", r.Method, r.URL.EscapedPath(), raw)
			}
		}

		route := r.Method + " " + r.URL.EscapedPath()

		f.mu.Lock()
		f.calls = append(f.calls, request{method: r.Method, path: r.URL.EscapedPath(), body: body})
		n := f.seen[route]
		f.seen[route]++
		f.mu.Unlock()

		a, ok := all[route]
		if answers := seq[route]; len(answers) > 0 {
			a, ok = answers[min(n, len(answers)-1)], true
		}

		if !ok {
			t.Errorf("unexpected call: %s %s", r.Method, r.URL.EscapedPath())

			w.WriteHeader(http.StatusTeapot)

			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(a.status)
		_, _ = io.WriteString(w, a.body)
	}))

	t.Cleanup(srv.Close)

	prevSkip := viperx.GetBool(config.SkipAuthKey)
	prevTok := viperx.GetString(config.DataRobotAPIKey)
	prevURL := viperx.GetString(config.DataRobotURL)

	viperx.Set(config.SkipAuthKey, true)
	viperx.Set(config.DataRobotAPIKey, "test-token")
	viperx.Set(config.DataRobotURL, srv.URL)

	t.Cleanup(func() {
		viperx.Set(config.SkipAuthKey, prevSkip)
		viperx.Set(config.DataRobotAPIKey, prevTok)
		viperx.Set(config.DataRobotURL, prevURL)
	})

	// No ambient consent: a test that wants the prompt skipped says --yes.
	t.Setenv(reader.NonInteractiveEnv, "")

	return f
}

// run executes `dr workload token-pool <args>` with authentication skipped
// and stdin empty, which is not a terminal, so a question is never answered.
func run(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()

	cmd := Cmd()
	skipAuth(cmd)

	var out, errOut bytes.Buffer

	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)

	err = cmd.Execute()

	return out.String(), errOut.String(), err
}

func skipAuth(cmd *cobra.Command) {
	cmd.PreRunE = nil

	for _, sub := range cmd.Commands() {
		skipAuth(sub)
	}
}

// project makes a directory whose .datarobot.yaml binds wl, with the
// manifest search bounded to it.
func project(t *testing.T) string {
	t.Helper()

	home := t.TempDir()
	testutil.SetTestHomeDir(t, home)

	dir := filepath.Join(home, "proj")
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, manifest.FileName),
		[]byte("workloadId: "+wl+"\nname: my-app\nartifact:\n  name: my-app-artifact\n"), 0o600))

	return dir
}

// obj decodes a JSON object literal, for comparing a request body.
func obj(t *testing.T, s string) any {
	t.Helper()

	var v any

	require.NoError(t, json.Unmarshal([]byte(s), &v))

	return v
}
