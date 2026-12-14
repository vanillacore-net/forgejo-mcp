// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestIsolation(t *testing.T) {
	p := profile{Origin: "https://git.example.org", TokenFile: "unused", Repos: []string{"example/demo"}, KeyHash: digest(strings.Repeat("a", 40))}
	h, e := handler([]profile{p})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = handler([]profile{p, p}); e == nil {
		t.Fatal("ambiguous identity")
	}
	for _, x := range []struct {
		key, origin string
		code        int
	}{{"", "", 401}, {strings.Repeat("x", 40), "", 401}, {strings.Repeat("a", 40), "https://evil.example", 403}, {strings.Repeat("a", 40), "", 200}} {
		req := httptest.NewRequest("POST", "https://mcp.example.org/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
		req.Header.Set("Origin", x.origin)
		req.Header.Set("Authorization", "Bearer "+x.key)
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != x.code || strings.Contains(w.Body.String(), "pr_create") || w.Code == 200 && !strings.Contains(w.Body.String(), "ci_failure") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	for _, q := range []logQuery{{URL: "https://evil.example/example/demo/actions/runs/1"}, {Repo: "other/demo", Run: 2}, {Repo: "example/demo", Run: 2, ID: 9}, {Repo: "../demo", Run: 1}} {
		if _, e := p.logs(context.Background(), q, true); e == nil || e.Error() == "missing Forgejo token" {
			t.Fatal(q, e)
		}
	}
}
func TestLogs(t *testing.T) {
	for _, mode := range []string{"web", "native", "mismatch", "denied"} {
		t.Run(mode, func(t *testing.T) {
			mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := r.URL.Path
				api := strings.HasPrefix(path, "/api/")
				if api != (r.Header.Get("Authorization") == "token synthetic") || api == (r.Header.Get("Cookie") != "") {
					t.Error("mixed credentials", path)
				}
				switch path {
				case "/api/v1/repos/example/demo/actions/runs/84":
					if mode == "denied" {
						w.WriteHeader(403)
						return
					}
					fmt.Fprint(w, `{"id":84,"index_in_repo":7,"repository":{"full_name":"example/demo"},"status":"failure"}`)
				case "/api/v1/repos/example/demo/actions/runs/84/jobs":
					if mode == "native" {
						fmt.Fprint(w, `[{"id":89,"status":"failure"}]`)
					} else {
						w.WriteHeader(404)
					}
				case "/api/v1/user":
					fmt.Fprint(w, `{"login":"reader"}`)
				case "/user/settings":
					if mode != "mismatch" {
						fmt.Fprint(w, `<input name="name" value="reader" data-name="reader">`)
					}
				case "/example/demo/actions/runs/7/jobs/0/attempt/1", "/example/demo/actions/runs/7/jobs/0/attempt/2":
					if r.Method != "POST" || mode != "web" {
						t.Error(path)
					}
					fmt.Fprint(w, `{"state":{"run":{"jobs":[{"status":"failure"}]},"currentJob":{"allAttempts":[{"number":2}],"steps":[{"status":"failure","summary":"compile"}]}}}`)
				case "/api/v1/repos/example/demo/actions/jobs/89/logs", "/example/demo/actions/runs/7/jobs/0/attempt/2/logs":
					fmt.Fprint(w, "ERROR: missing module\nAuthorization: Bearer private\nsynthetic\nend")
				default:
					t.Error(path)
					w.WriteHeader(404)
				}
			})
			srv := httptest.NewTLSServer(mux)
			defer srv.Close()
			old := client
			client = srv.Client()
			defer func() { client = old }()
			d := t.TempDir()
			p := profile{Origin: srv.URL, TokenFile: d + "/token", SessionFile: d + "/session", Repos: []string{"example/demo"}}
			if e := os.WriteFile(p.TokenFile, []byte("synthetic"), 0600); e != nil {
				t.Fatal(e)
			}
			if e := os.WriteFile(p.SessionFile, []byte(`{"host":"`+srv.URL+`","cookies":{"session":"fixture"}}`), 0600); e != nil {
				t.Fatal(e)
			}
			result, e := p.logs(t.Context(), logQuery{Repo: "example/demo", ID: 84}, true)
			if mode == "mismatch" || mode == "denied" {
				if e == nil {
					t.Fatal("access granted")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			b, _ := json.Marshal(result)
			s := string(b)
			if !strings.Contains(s, "missing module") || strings.Contains(s, "private") || strings.Contains(s, "synthetic") || mode == "web" && !strings.Contains(s, `"attempt":2`) {
				t.Fatal(s)
			}
		})
	}
}
