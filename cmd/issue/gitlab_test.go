package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agent-fox-dev/aflib/envelope"
)

func glIssue(iid int, state string) map[string]any {
	return map[string]any{
		"id": 100 + iid, "iid": iid, "title": "Slow start", "description": "d", "state": state,
		"web_url": "https://gitlab.example/g/s/p/-/issues/" + strconv.Itoa(iid),
		"author":  map[string]any{"username": "alice"}, "labels": []string{"perf"},
		"created_at": "2026-10-01T10:00:00Z", "updated_at": "2026-10-02T10:00:00Z",
	}
}

func glMR(iid int, state string) map[string]any {
	return map[string]any{
		"id": 200 + iid, "iid": iid, "title": "Speed up start", "description": "d", "state": state,
		"source_branch": "speed", "target_branch": "main", "sha": "f00d",
		"web_url":    "https://gitlab.example/g/s/p/-/merge_requests/" + strconv.Itoa(iid),
		"author":     map[string]any{"username": "bob"},
		"created_at": "2026-10-01T10:00:00Z", "updated_at": "2026-10-02T10:00:00Z",
	}
}

const glProject = "/api/v4/projects/g%2Fs%2Fp"

func TestGitLabReadMergeRequest(t *testing.T) {
	f := newFakeForge(t)
	gitlabEnv(t, f, "tok")
	f.on("GET", glProject+"/merge_requests/5", 200, glMR(5, "opened"))
	f.on("GET", glProject+"/merge_requests/5/notes", 200, []any{
		map[string]any{"id": 1, "body": "nice", "author": map[string]any{"username": "carol"}},
		map[string]any{"id": 2, "body": "changed the description", "system": true},
	})
	o := runIssue(t, "", "g/s/p!5")
	if o.code != 0 {
		t.Fatalf("exit %d: %s", o.code, o.stdout)
	}
	res := o.env.Result
	if res.Forge != "gitlab" || res.Repo != "g/s/p" || res.Ref != "g/s/p!5" {
		t.Errorf("forge %q repo %q ref %q", res.Forge, res.Repo, res.Ref)
	}
	if res.PullRequest == nil || res.PullRequest.HeadBranch != "speed" || res.Issue.State != "open" || len(res.Comments) != 1 {
		t.Errorf("pull request %+v issue %+v comments %v", res.PullRequest, res.Issue, res.Comments)
	}

	// The checks are the latest pipeline's jobs, the reviews its approvals
	// and then its notes, and the files its diffs.
	f.on("GET", glProject+"/merge_requests/5/pipelines", 200, []any{map[string]any{"id": 9}})
	f.onFunc("GET", glProject+"/pipelines/9/jobs", paged(true, []any{
		map[string]any{"id": 1, "name": "test", "stage": "test", "status": "success"},
		map[string]any{"id": 2, "name": "lint", "stage": "test", "status": "failed"},
	}))
	f.on("GET", glProject+"/merge_requests/5/approvals", 200, map[string]any{"approved_by": []any{
		map[string]any{"user": map[string]any{"username": "dave"}},
	}})
	f.onFunc("GET", glProject+"/merge_requests/5/diffs", paged(true, []any{
		map[string]any{"old_path": "main.go", "new_path": "main.go", "diff": "-a\n+b"},
		map[string]any{"old_path": "new.go", "new_path": "new.go", "new_file": true, "diff": "+c"},
	}))
	o = runIssue(t, "", "g/s/p!5", "--checks", "--reviews", "--files")
	if o.code != 0 {
		t.Fatalf("exit %d: %s", o.code, o.stdout)
	}
	res = o.env.Result
	if len(res.Checks) != 2 || len(res.Reviews) != 2 || res.Reviews[0].State != "approved" || res.Reviews[1].Body != "nice" ||
		len(res.Files) != 2 || res.Files[1].Status != "added" {
		t.Errorf("checks %v reviews %v files %v", res.Checks, res.Reviews, res.Files)
	}
	want := `issue: g/s/p!5 open pull request speed → main: "Speed up start" (1 comment); checks: 1 success, 1 failure; 2 reviews; 2 files changed`
	if o.env.Summary != want {
		t.Errorf("summary %q\nwant    %q", o.env.Summary, want)
	}

	for _, tc := range []struct {
		notes, want int
		truncated   bool
	}{{120, 120, false}, {501, 500, true}} {
		t.Run(fmt.Sprintf("%d notes", tc.notes), func(t *testing.T) {
			f := newFakeForge(t)
			gitlabEnv(t, f, "tok")
			f.on("GET", glProject+"/merge_requests/5", 200, glMR(5, "opened"))
			notes := make([]any, tc.notes)
			for i := range notes {
				notes[i] = map[string]any{"id": i + 1, "body": fmt.Sprintf("comment %d", i+1), "author": map[string]any{"username": "carol"}}
			}
			f.onFunc("GET", glProject+"/merge_requests/5/notes", paged(true, notes))
			checkCommentsRead(t, runIssue(t, "", "g/s/p!5"), tc.want, tc.truncated)
		})
	}
}

func TestGitLabIssueIsNotAMergeRequest(t *testing.T) {
	f := newFakeForge(t)
	gitlabEnv(t, f, "tok")
	o := runIssue(t, "", "g/s/p#5", "--merge")
	if o.code != 2 || !strings.Contains(o.env.Error.Message, "on GitLab g/s/p#5 is an issue: a merge request is g/s/p!5") {
		t.Errorf("exit %d: %s", o.code, o.stdout)
	}
	if got := f.requests(); len(got) != 0 {
		t.Errorf("sent %v", got)
	}
}

func TestGitLabCreateIgnoresAssignees(t *testing.T) {
	f := newFakeForge(t)
	gitlabEnv(t, f, "tok")
	f.on("POST", glProject+"/issues", 201, glIssue(9, "opened"))
	o := runIssue(t, "", "g/s/p", "--create", "--title", "Slow start", "--assignee", "alice")
	if o.code != 0 || o.env.Result.Ref != "g/s/p#9" {
		t.Fatalf("exit %d: %s", o.code, o.stdout)
	}
	if len(o.env.Warnings) != 1 || o.env.Warnings[0].Code != envelope.WarnAssigneesIgnored || o.env.Warnings[0].Severity != envelope.SeverityHigh {
		t.Errorf("warnings %+v", o.env.Warnings)
	}
	if !strings.HasSuffix(o.env.Summary, "; 1 high-severity warning") {
		t.Errorf("summary %q", o.env.Summary)
	}
	if p := f.find(t, "POST", glProject+"/issues").Body; p["description"] != "" || p["assignees"] != nil {
		t.Errorf("payload %v", p)
	}
}

func TestGitLabCloseMergeRequest(t *testing.T) {
	f := newFakeForge(t)
	gitlabEnv(t, f, "tok")
	f.on("GET", glProject+"/merge_requests/5", 200, glMR(5, "opened"))
	f.on("GET", glProject+"/merge_requests/5/notes", 200, []any{})
	f.on("PUT", glProject+"/merge_requests/5", 200, glMR(5, "closed"))
	o := runIssue(t, "", "g/s/p!5", "--close")
	if o.code != 0 || o.env.Summary != "issue: closed g/s/p!5" {
		t.Fatalf("exit %d: %s", o.code, o.stdout)
	}
	if p := f.find(t, "PUT", glProject+"/merge_requests/5").Body; p["state_event"] != "close" {
		t.Errorf("payload %v", p)
	}
	if o.env.SideEffects[0].Kind != "pull_request" {
		t.Errorf("side_effects %+v", o.env.SideEffects)
	}
}

func TestGitLabCreateLabelDefaultsTheColour(t *testing.T) {
	f := newFakeForge(t)
	gitlabEnv(t, f, "tok")
	f.on("POST", glProject+"/labels", 201, map[string]any{"name": "perf"})
	o := runIssue(t, "", "g/s/p", "--create-label", "perf")
	if o.code != 0 {
		t.Fatalf("exit %d: %s", o.code, o.stdout)
	}
	if p := f.find(t, "POST", glProject+"/labels").Body; p["color"] != "#ededed" {
		t.Errorf("payload %v", p)
	}

	// A label the project holds is read, not changed, and the envelope is
	// the one of a label created.
	held := newFakeForge(t)
	gitlabEnv(t, held, "tok")
	held.on("POST", glProject+"/labels", 409, map[string]any{"message": "Label already exists"})
	held.on("GET", glProject+"/labels/perf", 200, map[string]any{"name": "perf", "color": "#123456"})
	sameEnvelope(t, runIssue(t, "", "g/s/p", "--create-label", "perf"), o)
	held.find(t, "GET", glProject+"/labels/perf")
	if w := held.writes(); !slices.Equal(w, []string{"POST " + glProject + "/labels"}) {
		t.Errorf("writes %v, want the create alone", w)
	}
}

func TestGitLabList(t *testing.T) {
	f := newFakeForge(t)
	gitlabEnv(t, f, "")
	f.on("GET", glProject+"/issues", 200, []any{glIssue(2, "opened"), glIssue(1, "opened")})
	o := runIssue(t, "", "g/s/p", "--list", "--sort", "updated", "--direction", "asc")
	if o.code != 0 || len(o.env.Result.Issues) != 2 {
		t.Fatalf("exit %d: %s", o.code, o.stdout)
	}
	q := f.find(t, "GET", glProject+"/issues").Query
	for _, want := range []string{"state=opened", "order_by=updated_at", "sort=asc"} {
		if !strings.Contains(q, want) {
			t.Errorf("query %q has no %q", q, want)
		}
	}
	if got := []int{o.env.Result.Issues[0].Number, o.env.Result.Issues[1].Number}; !slices.Equal(got, []int{2, 1}) {
		t.Errorf("issues %v", got)
	}

	checkListLimits(t, gitlabEnv, glProject+"/issues", []any{glIssue(3, "opened"), glIssue(2, "opened"), glIssue(1, "opened")}, "g/s/p")
}

// A GitLab comment is written with its note's id and last update time.
func TestGitLabReadWritesTheCommentsIDAndUpdateTime(t *testing.T) {
	f := newFakeForge(t)
	gitlabEnv(t, f, "tok")
	f.on("GET", glProject+"/merge_requests/5", 200, glMR(5, "opened"))
	f.on("GET", glProject+"/merge_requests/5/notes", 200, []any{
		map[string]any{"id": 1, "body": "nice", "author": map[string]any{"username": "carol"},
			"created_at": "2026-10-02T10:00:00Z", "updated_at": "2026-10-03T10:00:00Z"},
	})
	o := runIssue(t, "", "g/s/p!5")
	if o.code != 0 {
		t.Fatalf("exit %d: %s", o.code, o.stdout)
	}
	cs := o.env.Result.Comments
	if len(cs) != 1 || cs[0].ID != 1 || !cs[0].UpdatedAt.Equal(time.Date(2026, 10, 3, 10, 0, 0, 0, time.UTC)) {
		t.Errorf("comments %+v, want id 1 updated 2026-10-03T10:00:00Z", cs)
	}
}

// The summary counts the checks by the values every forge shares: a pending
// job is queued, and a failed job allowed to fail neutral.
func TestGitLabReadCountsChecksByTheirValues(t *testing.T) {
	f := newFakeForge(t)
	gitlabEnv(t, f, "tok")
	f.on("GET", glProject+"/merge_requests/5", 200, glMR(5, "opened"))
	f.on("GET", glProject+"/merge_requests/5/notes", 200, []any{})
	f.on("GET", glProject+"/merge_requests/5/pipelines", 200, []any{map[string]any{"id": 9}})
	f.onFunc("GET", glProject+"/pipelines/9/jobs", paged(true, []any{
		map[string]any{"id": 1, "name": "build", "stage": "build", "status": "running"},
		map[string]any{"id": 2, "name": "test", "stage": "test", "status": "pending"},
		map[string]any{"id": 3, "name": "lint", "stage": "test", "status": "failed", "allow_failure": true},
	}))
	o := runIssue(t, "", "g/s/p!5", "--checks")
	if o.code != 0 {
		t.Fatalf("exit %d: %s", o.code, o.stdout)
	}
	if want := "checks: 1 in_progress, 1 queued, 1 neutral"; !strings.Contains(o.env.Summary, want) {
		t.Errorf("summary %q, want it to hold %q", o.env.Summary, want)
	}
}

// An operator reads a GitLab project that reports no squash option: the
// output has the merge settings the project reports and no squash member.
func TestGitLabReadRepositoryLeavesOutAnUnreportedSquashOption(t *testing.T) {
	f := newFakeForge(t)
	gitlabEnv(t, f, "tok")
	f.on("GET", glProject, 200, map[string]any{
		"path_with_namespace": "g/s/p", "default_branch": "main", "visibility": "public", "merge_method": "merge",
	})
	// The project's URL is on the forge the environment's API URL names.
	o := runIssue(t, "", f.srv.URL+"/g/s/p")
	if o.code != 0 {
		t.Fatalf("exit %d: %s", o.code, o.stdout)
	}
	var doc struct {
		Result struct {
			Repository map[string]any `json:"repository"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(o.stdout), &doc); err != nil {
		t.Fatal(err)
	}
	repo := doc.Result.Repository
	if repo["allow_merge_commit"] != true || repo["allow_rebase_merge"] != false {
		t.Errorf("repository %v, want allow_merge_commit true and allow_rebase_merge false", repo)
	}
	if v, ok := repo["allow_squash_merge"]; ok {
		t.Errorf("allow_squash_merge = %v, want no member: the project reports no squash option", v)
	}
}
