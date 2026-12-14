// SPDX-License-Identifier: Apache-2.0
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/net/html"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
)

type logQuery struct {
	URL     string `json:"url,omitempty"`
	Repo    string `json:"repo,omitempty"`
	Run     int    `json:"run,omitempty" jsonschema:"web run number"`
	ID      int    `json:"run_id,omitempty" jsonschema:"REST database ID"`
	Job     *int   `json:"job,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
	Tail    int    `json:"tail,omitempty"`
}
type run struct {
	ID         int    `json:"id"`
	Number     int    `json:"index_in_repo"`
	Status     string `json:"status"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}
type jobList struct {
	Jobs []job `json:"jobs"`
}

func (l *jobList) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '[' {
		return json.Unmarshal(b, &l.Jobs)
	}
	type envelope jobList
	return json.Unmarshal(b, (*envelope)(l))
}

type job struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
}

var runPath = regexp.MustCompile(`^/([^/]+/[^/]+)/actions/runs/([1-9][0-9]*)(?:/jobs/([0-9]+)(?:/attempt/([1-9][0-9]*))?)?/?$`)
var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
var secret = regexp.MustCompile(`(?i)(authorization|cookie|password|token|secret|api[_-]?key)["']?\s*[:=].*|https?://[^/\s]+@|\b(?:gh[pousr]_|github_pat_)[a-zA-Z0-9_]+`)
var signal = regexp.MustCompile(`(?i)\berror\b|\bfatal\b|not found|panic:|exitcode|assertionerror|failed:`)

func clip(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}
func (f *forge) clean(s string) string {
	s = strings.ReplaceAll(s, f.token, "[masked]")
	for _, v := range f.cookies {
		if len(v) > 6 {
			s = strings.ReplaceAll(s, v, "[masked]")
		}
	}
	return secret.ReplaceAllString(ansi.ReplaceAllString(s, ""), "[masked]")
}
func (p profile) logs(ctx context.Context, q logQuery, failure bool) (object, error) {
	if q.URL != "" {
		u, e := url.Parse(q.URL)
		if e != nil || u.User != nil || u.Scheme+"://"+u.Host != p.Origin || q.Repo != "" || q.Run != 0 || q.ID != 0 {
			return nil, errors.New("use one run URL on the configured origin")
		}
		m := runPath.FindStringSubmatch(u.EscapedPath())
		if m == nil {
			return nil, errors.New("invalid run link")
		}
		q.Repo = m[1]
		q.Run, _ = strconv.Atoi(m[2])
		if m[3] != "" {
			i, _ := strconv.Atoi(m[3])
			q.Job = &i
		}
		if m[4] != "" {
			q.Attempt, _ = strconv.Atoi(m[4])
		}
	}
	if q.ID < 0 || q.Run < 0 || (q.Run == 0) == (q.ID == 0) || q.Tail < 0 || q.Tail > 200 || q.Attempt < 0 || (q.Job != nil && *q.Job < 0) {
		return nil, errors.New("provide URL or repo and exactly one of run/run_id; tail 1..200")
	}
	if q.Tail == 0 {
		q.Tail = 35
	}
	f, e := p.open(q.Repo)
	if e != nil {
		return nil, e
	}
	r, e := f.resolve(ctx, q)
	if e != nil {
		return nil, e
	}
	out := object{"run": r.Number, "run_id": r.ID, "status": r.Status, "url": fmt.Sprintf("%s/%s/actions/runs/%d", p.Origin, f.repo, r.Number)}
	var list jobList
	e = f.api(ctx, fmt.Sprintf("/actions/runs/%d/jobs", r.ID), &list)
	web := e == statusError(404) || e == statusError(405)
	if web || q.Attempt > 0 && e == nil {
		if e = f.authorizeWeb(ctx); e != nil {
			return nil, e
		}
		web = true
		state, err := f.state(ctx, r.Number, 0, 1)
		if err != nil {
			return nil, err
		}
		list.Jobs = state.State.Run.Jobs
		out["source"] = "webui"
	} else if e != nil {
		return nil, e
	} else {
		out["source"] = "rest"
	}
	if list.Jobs == nil {
		return nil, errors.New("missing jobs in Forgejo response")
	}
	if q.Job != nil && *q.Job >= len(list.Jobs) {
		return nil, errors.New("job index out of range")
	}
	results := []object{}
	for i, j := range list.Jobs {
		if q.Job != nil && i != *q.Job {
			continue
		}
		status := j.Status
		if j.Conclusion != "" {
			status = j.Conclusion
		}
		if q.Job == nil && ((!failure && i != 0) || (failure && status != "failure" && status != "cancelled")) {
			continue
		}
		if len(results) == 5 {
			out["more_jobs"] = true
			break
		}
		row := object{"job": i, "name": f.clean(j.Name), "status": status}
		var path string
		if web {
			state, err := f.state(ctx, r.Number, i, 1)
			if err != nil {
				return nil, err
			}
			attempt := q.Attempt
			if attempt == 0 {
				attempt = 1
				for _, a := range state.State.CurrentJob.AllAttempts {
					attempt = max(attempt, a.Number)
				}
			}
			if attempt != 1 {
				state, err = f.state(ctx, r.Number, i, attempt)
				if err != nil {
					return nil, err
				}
			}
			row["attempt"] = attempt
			for k, s := range state.State.CurrentJob.Steps {
				if s.Status == "failure" || s.Status == "cancelled" {
					row["failed_step"] = k
					row["summary"] = f.clean(s.Summary)
					break
				}
			}
			path = fmt.Sprintf("/%s/actions/runs/%d/jobs/%d/attempt/%d/logs", f.repo, r.Number, i, attempt)
		} else {
			if j.ID < 1 {
				return nil, errors.New("missing job ID")
			}
			path = fmt.Sprintf("/api/v1/repos/%s/actions/jobs/%d/logs", f.repo, j.ID)
		}
		if status != "waiting" && status != "queued" && status != "skipped" {
			b, err := f.request(ctx, "GET", path, nil, web)
			if err != nil {
				return nil, err
			}
			if strings.HasPrefix(strings.TrimSpace(string(b)), "<") {
				return nil, errors.New("unexpected markup instead of log")
			}
			lines := strings.Split(strings.TrimSpace(f.clean(string(b))), "\n")
			hints := []string{}
			for _, l := range lines {
				if signal.MatchString(l) && len(hints) < 8 {
					hints = append(hints, clip(l, 400))
				}
			}
			row["evidence"] = hints
			tail := strings.Join(lines[max(0, len(lines)-q.Tail):], "\n")
			if len(tail) > 16000 {
				tail = tail[len(tail)-16000:]
			}
			row["tail"] = tail
		}
		results = append(results, row)
	}
	out["jobs"] = results
	return out, nil
}
func (f *forge) resolve(ctx context.Context, q logQuery) (run, error) {
	var r run
	if q.ID != 0 {
		if e := f.api(ctx, fmt.Sprintf("/actions/runs/%d", q.ID), &r); e != nil {
			return r, e
		}
		if r.ID != q.ID || r.Number < 1 || !strings.EqualFold(r.Repository.FullName, f.repo) {
			return run{}, errors.New("run identity mismatch")
		}
		return r, nil
	}
	for page := 1; page <= 10; page++ {
		var l struct {
			Runs []run `json:"workflow_runs"`
		}
		if e := f.api(ctx, fmt.Sprintf("/actions/runs?limit=30&page=%d", page), &l); e != nil {
			return r, e
		}
		for _, x := range l.Runs {
			if x.Number == q.Run && x.ID > 0 && strings.EqualFold(x.Repository.FullName, f.repo) {
				return x, nil
			}
		}
		if len(l.Runs) == 0 {
			break
		}
	}
	return r, errors.New("run not found in first ten pages; use run_id")
}

// Check the session against the authenticated API identity, never just a cookie filename.
func (f *forge) authorizeWeb(ctx context.Context) error {
	if f.SessionFile == "" && f.PasswordFile == "" {
		return errors.New("web session required for this Forgejo version or attempt")
	}
	var user struct{ Login string }
	b, e := f.request(ctx, "GET", "/api/v1/user", nil, false)
	if e != nil {
		return e
	}
	if json.Unmarshal(b, &user) != nil || user.Login == "" {
		return errors.New("unknown API identity")
	}
	if f.PasswordFile != "" {
		return f.login(ctx, user.Login)
	}
	var session struct {
		Host    string
		Cookies map[string]string
	}
	b, e = os.ReadFile(f.SessionFile)
	if e != nil || json.Unmarshal(b, &session) != nil || session.Host != f.Origin || len(session.Cookies) == 0 {
		return errors.New("invalid session file or origin")
	}
	f.cookies = session.Cookies
	return f.verify(ctx, user.Login)
}
func (f *forge) verify(ctx context.Context, login string) error {
	b, e := f.request(ctx, "GET", "/user/settings", nil, true)
	if e != nil {
		return fmt.Errorf("refresh web session: %w", e)
	}
	z := html.NewTokenizer(strings.NewReader(string(b)))
	for {
		t := z.Next()
		if t == html.ErrorToken {
			break
		}
		if t != html.SelfClosingTagToken && t != html.StartTagToken {
			continue
		}
		el := z.Token()
		if el.Data != "input" {
			continue
		}
		attrs := map[string]string{}
		for _, a := range el.Attr {
			attrs[a.Key] = a.Val
		}
		if attrs["name"] == "name" && attrs["data-name"] == login && attrs["value"] == login {
			return nil
		}
	}
	return errors.New("web session identity mismatch or expired")
}

type webState struct {
	State struct {
		Run        struct{ Jobs []job }
		CurrentJob struct {
			AllAttempts []struct{ Number int }
			Steps       []struct{ Summary, Status string }
		}
	}
}

func (f *forge) state(ctx context.Context, n, i, a int) (webState, error) {
	var s webState
	b, e := f.request(ctx, "POST", fmt.Sprintf("/%s/actions/runs/%d/jobs/%d/attempt/%d", f.repo, n, i, a), object{"logCursors": []int{}}, true)
	if e != nil {
		return s, e
	}
	if json.Unmarshal(b, &s) != nil || s.State.Run.Jobs == nil {
		return s, errors.New("unsupported WebUI response")
	}
	return s, nil
}
