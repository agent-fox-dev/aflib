package issuex

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// listHandler answers every request with a page of items the way forge pages
// a list: the page and per_page of the query, a next-page header while items
// remain, and 500 for the page failAt. A pull request read's side reads are
// answered as sideRead says. It records every request in rec.
func listHandler(forge ForgeType, items []string, failAt int, rec *recorder) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rec.record(request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query()})
		if side := sideRead(r.URL.Path); side != "" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(side))
			return
		}
		page, err := strconv.Atoi(r.URL.Query().Get("page"))
		if err != nil || page < 1 {
			page = 1
		}
		size, err := strconv.Atoi(r.URL.Query().Get("per_page"))
		if err != nil || size < 1 {
			size = 20
		}
		w.Header().Set("Content-Type", "application/json")
		if page == failAt {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message": "the list is unavailable"}`))
			return
		}
		start := min((page-1)*size, len(items))
		end := min(start+size, len(items))
		if end < len(items) {
			if forge == ForgeTypeGitLab {
				gitlabNext(w, r, page+1)
			} else {
				githubNext(w, r, page+1)
			}
		}
		body := "[" + strings.Join(items[start:end], ",") + "]"
		if strings.HasSuffix(r.URL.Path, "/check-runs") {
			body = fmt.Sprintf(`{"total_count": %d, "check_runs": %s}`, len(items), body)
		}
		_, _ = w.Write([]byte(body))
	}
}

// sideRead is the answer to a request a pull request read sends beside its
// list, or "" for any other: GitHub's read of the pull request, whose head is
// aaa, and GitLab's of the merge request's latest pipeline, 7, and of its
// approvals, none.
func sideRead(p string) string {
	switch {
	case strings.HasSuffix(p, "/approvals"):
		return `{"approved_by": []}`
	case strings.HasSuffix(p, "/pipelines"):
		return `[{"id": 7, "status": "success"}]`
	case path.Base(path.Dir(p)) == "pulls":
		return `{"number": 1, "head": {"sha": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}`
	}
	return ""
}

// listRequests is reqs without the side reads.
func listRequests(reqs []request) []request {
	return slices.DeleteFunc(reqs, func(q request) bool { return sideRead(q.Path) != "" })
}

// listServer is a forge holding items, served by listHandler.
func listServer(t *testing.T, forge ForgeType, items []string, failAt int) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(listHandler(forge, items, failAt, rec))
	t.Cleanup(srv.Close)
	return srv, rec
}

func githubNext(w http.ResponseWriter, r *http.Request, next int) {
	w.Header().Set("Link", fmt.Sprintf(`<http://%s%s?page=%d>; rel="next", <http://%s%s?page=99>; rel="last"`, r.Host, r.URL.Path, next, r.Host, r.URL.Path))
}

func gitlabNext(w http.ResponseWriter, _ *http.Request, next int) {
	w.Header().Set("X-Next-Page", strconv.Itoa(next))
}

// jsonItems is n objects of the form format, which takes the object's running
// number, numbered from first.
func jsonItems(first, n int, format string) []string {
	items := make([]string, n)
	for i := range items {
		items[i] = fmt.Sprintf(format, first+i)
	}
	return items
}

const (
	ghIssueJSON = `{"number": %d, "title": "issue"}`
	ghPullJSON  = `{"number": %d, "title": "pull", "pull_request": {}}`
	glIssueJSON = `{"iid": %d, "title": "issue", "state": "opened"}`

	ghFileJSON     = `{"filename": "file %d", "status": "modified"}`
	ghReviewJSON   = `{"body": "review %d", "state": "COMMENTED"}`
	ghCheckRunJSON = `{"name": "check %d", "status": "completed", "conclusion": "success"}`
	glDiffJSON     = `{"old_path": "file %[1]d", "new_path": "file %[1]d", "diff": "+a"}`
	glNoteJSON     = `{"id": %[1]d, "body": "review %[1]d"}`
	glJobJSON      = `{"id": %[1]d, "name": "check %[1]d", "status": "success"}`
)

// datedComments is n comments as the forge writes them, numbered from 1 and
// created a minute apart; on GitLab the notes at the indexes system are
// system notes.
func datedComments(forge ForgeType, n int, system ...int) []string {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	items := make([]string, n)
	for i := range items {
		at := start.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		if forge == ForgeTypeGitLab {
			items[i] = fmt.Sprintf(`{"id": %d, "body": "comment %d", "system": %t, "created_at": %q}`, i+1, i+1, slices.Contains(system, i), at)
		} else {
			items[i] = fmt.Sprintf(`{"id": %d, "body": "comment %d", "created_at": %q}`, i+1, i+1, at)
		}
	}
	return items
}

// inCreationOrder fails the test unless the comments were created one after
// the other.
func inCreationOrder(t *testing.T, comments []Comment) {
	t.Helper()
	for i := 1; i < len(comments); i++ {
		if !comments[i].CreatedAt.After(comments[i-1].CreatedAt) {
			t.Errorf("comment %d was created at %v, not after %v", i, comments[i].CreatedAt, comments[i-1].CreatedAt)
			return
		}
	}
}

func issueNumbers(issues []Issue) []int {
	out := make([]int, len(issues))
	for i, is := range issues {
		out[i] = is.Number
	}
	return out
}

// commentNumbers is the running numbers datedComments gave the comments.
func commentNumbers(comments []Comment) []int {
	out := make([]int, len(comments))
	for i, c := range comments {
		out[i], _ = strconv.Atoi(strings.TrimPrefix(c.Body, "comment "))
	}
	return out
}

// numbered is the number each item's label ends with.
func numbered[T any](items []T, label func(T) string) []int {
	out := make([]int, len(items))
	for i, item := range items {
		words := strings.Fields(label(item))
		if len(words) > 0 {
			out[i], _ = strconv.Atoi(words[len(words)-1])
		}
	}
	return out
}

// readPages follows the positions of read from its first page of size items,
// and returns the pages.
func readPages[T any](t *testing.T, size int, read func(Page) (List[T], error)) [][]T {
	t.Helper()
	var pages [][]T
	p := Page{Size: size}
	for {
		l, err := read(p)
		if err != nil {
			t.Fatalf("page %d: %v", len(pages)+1, err)
		}
		pages = append(pages, l.Items)
		if l.Next == "" || len(pages) > 10 {
			return pages
		}
		p.Position = l.Next
	}
}

// pageSizes is how many items each page holds.
func pageSizes[T any](pages [][]T) []int {
	out := make([]int, len(pages))
	for i, p := range pages {
		out[i] = len(p)
	}
	return out
}

// upTo is 1 to n.
func upTo(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i + 1
	}
	return out
}

func forgeClient(t *testing.T, forge ForgeType, apiURL string) Client {
	t.Helper()
	c, err := New(Config{Forge: forge, APIURL: apiURL, Token: "tok"})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	return c
}

var (
	listRepo = Repo{Owner: "o", Name: "r"}
	listRef  = IssueRef{Repo: listRepo, Number: 1}
)

// pagedRead is one of the paged reads on one forge: the list it reads, one
// page of it, and its read-all form, each giving the items' running numbers.
type pagedRead struct {
	name  string
	forge ForgeType
	items func(n int) []string
	page  func(c Client, p Page) ([]int, string, error)
	all   func(c Client, max int) ([]int, bool, error)
}

// threadRead is the pagedRead of a list of listRef: list reads a page of it,
// all reads it whole, and label is what an item's running number ends.
func threadRead[T any](name string, forge ForgeType, format string,
	list func(Client, context.Context, IssueRef, Page) (List[T], error),
	all func(context.Context, Client, IssueRef, int) ([]T, bool, error),
	label func(T) string) pagedRead {
	ctx := context.Background()
	return pagedRead{
		name:  name,
		forge: forge,
		items: func(n int) []string { return jsonItems(1, n, format) },
		page: func(c Client, p Page) ([]int, string, error) {
			l, err := list(c, ctx, listRef, p)
			return numbered(l.Items, label), l.Next, err
		},
		all: func(c Client, max int) ([]int, bool, error) {
			items, more, err := all(ctx, c, listRef, max)
			return numbered(items, label), more, err
		},
	}
}

func pagedReads() []pagedRead {
	ctx := context.Background()
	issues := func(c Client, p Page) ([]int, string, error) {
		l, err := c.ListIssues(ctx, listRepo, IssueFilter{}, p)
		return issueNumbers(l.Items), l.Next, err
	}
	allIssues := func(c Client, max int) ([]int, bool, error) {
		items, more, err := ReadAllIssues(ctx, c, listRepo, IssueFilter{}, max)
		return issueNumbers(items), more, err
	}
	comments := func(c Client, p Page) ([]int, string, error) {
		l, err := c.ListComments(ctx, listRef, p)
		return commentNumbers(l.Items), l.Next, err
	}
	allComments := func(c Client, max int) ([]int, bool, error) {
		items, more, err := ReadAllComments(ctx, c, listRef, max)
		return commentNumbers(items), more, err
	}
	formatted := func(format string) func(int) []string {
		return func(n int) []string { return jsonItems(1, n, format) }
	}
	dated := func(forge ForgeType) func(int) []string {
		return func(n int) []string { return datedComments(forge, n) }
	}
	fileName := func(f ChangedFile) string { return f.Filename }
	reviewBody := func(r Review) string { return r.Body }
	checkName := func(r CheckRun) string { return r.Name }
	return []pagedRead{
		{"github issues", ForgeTypeGitHub, formatted(ghIssueJSON), issues, allIssues},
		{"github comments", ForgeTypeGitHub, dated(ForgeTypeGitHub), comments, allComments},
		{"gitlab issues", ForgeTypeGitLab, formatted(glIssueJSON), issues, allIssues},
		{"gitlab comments", ForgeTypeGitLab, dated(ForgeTypeGitLab), comments, allComments},
		threadRead("github changed files", ForgeTypeGitHub, ghFileJSON, Client.ListChangedFiles, ReadAllChangedFiles, fileName),
		threadRead("github reviews", ForgeTypeGitHub, ghReviewJSON, Client.ListReviews, ReadAllReviews, reviewBody),
		threadRead("github check runs", ForgeTypeGitHub, ghCheckRunJSON, Client.ListCheckRuns, ReadAllCheckRuns, checkName),
		threadRead("gitlab changed files", ForgeTypeGitLab, glDiffJSON, Client.ListChangedFiles, ReadAllChangedFiles, fileName),
		threadRead("gitlab reviews", ForgeTypeGitLab, glNoteJSON, Client.ListReviews, ReadAllReviews, reviewBody),
		threadRead("gitlab check runs", ForgeTypeGitLab, glJobJSON, Client.ListCheckRuns, ReadAllCheckRuns, checkName),
	}
}

func TestPagedReads_FirstPage(t *testing.T) {
	cases := []struct {
		size, items int
		next        bool
	}{{2, 2, true}, {5, 5, false}, {100, 5, false}}
	for _, read := range pagedReads() {
		for _, tc := range cases {
			t.Run(fmt.Sprintf("%s, size %d", read.name, tc.size), func(t *testing.T) {
				srv, rec := listServer(t, read.forge, read.items(5), 0)
				got, next, err := read.page(forgeClient(t, read.forge, srv.URL), Page{Size: tc.size})
				if err != nil {
					t.Fatalf("read failed: %v", err)
				}
				if !slices.Equal(got, upTo(tc.items)) || (next != "") != tc.next {
					t.Errorf("items %v next %q, want %v and a next position %v", got, next, upTo(tc.items), tc.next)
				}
				reqs := listRequests(rec.all())
				if len(reqs) != 1 || reqs[0].Query.Get("per_page") != strconv.Itoa(tc.size) {
					t.Errorf("the forge saw %+v, want one request with per_page=%d", reqs, tc.size)
				}
			})
		}
	}
}

func TestPagedReads_FollowingPositionsReadsEachItemOnce(t *testing.T) {
	for _, read := range pagedReads() {
		t.Run(read.name, func(t *testing.T) {
			srv, rec := listServer(t, read.forge, read.items(5), 0)
			c := forgeClient(t, read.forge, srv.URL)
			var all []int
			p := Page{Size: 2}
			for {
				got, next, err := read.page(c, p)
				if err != nil {
					t.Fatalf("read failed: %v", err)
				}
				all = append(all, got...)
				if next == "" {
					break
				}
				if len(rec.all()) > 8 {
					t.Fatalf("the positions do not end; read %v", all)
				}
				p.Position = next
			}
			// A side read (the head, the pipeline, the approvals) is sent
			// once, for the first page.
			lists := len(listRequests(rec.all()))
			if !slices.Equal(all, upTo(5)) || lists != 3 || len(rec.all())-lists > 1 {
				t.Errorf("read %v in %d list requests and %d side reads, want %v in 3 and at most 1", all, lists, len(rec.all())-lists, upTo(5))
			}
		})
	}
}

func TestPagedReads_RefuseASizeOutsideOneTo100(t *testing.T) {
	for _, read := range pagedReads() {
		for _, size := range []int{0, -1, 101, 1, 100} {
			t.Run(fmt.Sprintf("%s, size %d", read.name, size), func(t *testing.T) {
				srv, rec := listServer(t, read.forge, read.items(5), 0)
				got, next, err := read.page(forgeClient(t, read.forge, srv.URL), Page{Size: size})
				if size == 1 || size == 100 {
					if err != nil {
						t.Errorf("size %d refused: %v", size, err)
					}
					return
				}
				if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), fmt.Sprintf("size %d", size)) {
					t.Errorf("err = %v, want ErrInvalidRequest naming the size", err)
				}
				if len(got) != 0 || next != "" || len(rec.all()) != 0 {
					t.Errorf("items %v next %q and %d requests, want nothing", got, next, len(rec.all()))
				}
			})
		}
	}
}

func TestPagedReads_RefuseAPositionOfAnotherList(t *testing.T) {
	// One object that reads as an issue and as a comment on both forges.
	const item = `{"number": %[1]d, "iid": %[1]d, "id": %[1]d, "body": "comment %[1]d"}`
	for _, forge := range []ForgeType{ForgeTypeGitHub, ForgeTypeGitLab} {
		t.Run(string(forge), func(t *testing.T) {
			srv, rec := listServer(t, forge, jsonItems(1, 5, item), 0)
			c := forgeClient(t, forge, srv.URL)
			ctx := context.Background()
			open := IssueFilter{State: "open"}
			issues, err := c.ListIssues(ctx, listRepo, open, Page{Size: 2})
			if err != nil || issues.Next == "" {
				t.Fatalf("ListIssues = %+v, %v; want a next position", issues, err)
			}
			comments, err := c.ListComments(ctx, listRef, Page{Size: 2})
			if err != nil || comments.Next == "" {
				t.Fatalf("ListComments = %+v, %v; want a next position", comments, err)
			}
			files, err := c.ListChangedFiles(ctx, listRef, Page{Size: 2})
			if err != nil || files.Next == "" {
				t.Fatalf("ListChangedFiles = %+v, %v; want a next position", files, err)
			}
			runs, err := c.ListCheckRuns(ctx, listRef, Page{Size: 2})
			if err != nil || runs.Next == "" {
				t.Fatalf("ListCheckRuns = %+v, %v; want a next position", runs, err)
			}
			p, cp, fp, kp := issues.Next, comments.Next, files.Next, runs.Next
			edited := p[:len(p)-1] + "A"
			if strings.HasSuffix(p, "A") {
				edited = p[:len(p)-1] + "B"
			}
			// Each read reports whether it returned the zero List.
			listIssues := func(repo Repo, f IssueFilter, page Page) func() (bool, error) {
				return func() (bool, error) { return zeroList(c.ListIssues(ctx, repo, f, page)) }
			}
			listComments := func(ref IssueRef, page Page) func() (bool, error) {
				return func() (bool, error) { return zeroList(c.ListComments(ctx, ref, page)) }
			}
			listFiles := func(ref IssueRef, page Page) func() (bool, error) {
				return func() (bool, error) { return zeroList(c.ListChangedFiles(ctx, ref, page)) }
			}
			listReviews := func(ref IssueRef, page Page) func() (bool, error) {
				return func() (bool, error) { return zeroList(c.ListReviews(ctx, ref, page)) }
			}
			listChecks := func(ref IssueRef, page Page) func() (bool, error) {
				return func() (bool, error) { return zeroList(c.ListCheckRuns(ctx, ref, page)) }
			}
			misuses := []struct {
				name string
				read func() (bool, error)
			}{
				{"an issue list's position for comments", listComments(listRef, Page{Size: 2, Position: p})},
				{"another repository", listIssues(Repo{Owner: "o", Name: "other"}, open, Page{Size: 2, Position: p})},
				{"another state", listIssues(listRepo, IssueFilter{State: "closed"}, Page{Size: 2, Position: p})},
				{"another label", listIssues(listRepo, IssueFilter{State: "open", Labels: []string{"bug"}}, Page{Size: 2, Position: p})},
				{"another page size", listIssues(listRepo, open, Page{Size: 3, Position: p})},
				{"another thread's comments", listComments(IssueRef{Repo: listRepo, Number: 2}, Page{Size: 2, Position: cp})},
				{"a string that is no position", listIssues(listRepo, open, Page{Size: 2, Position: "garbage"})},
				{"an edited position", listIssues(listRepo, open, Page{Size: 2, Position: edited})},
				{"a comment list's position for changed files", listFiles(listRef, Page{Size: 2, Position: cp})},
				{"a changed-files position for reviews", listReviews(listRef, Page{Size: 2, Position: fp})},
				{"a check-run position for changed files", listFiles(listRef, Page{Size: 2, Position: kp})},
				{"another pull request's check runs", listChecks(IssueRef{Repo: listRepo, Number: 2}, Page{Size: 2, Position: kp})},
				{"a check-run position for another page size", listChecks(listRef, Page{Size: 3, Position: kp})},
			}
			for _, m := range misuses {
				before := len(rec.all())
				zero, err := m.read()
				if !errors.Is(err, ErrInvalidRequest) {
					t.Errorf("%s: err = %v, want ErrInvalidRequest", m.name, err)
				}
				if !zero {
					t.Errorf("%s: the list is not the zero List", m.name)
				}
				if sent := len(rec.all()) - before; sent != 0 {
					t.Errorf("%s: %d requests sent, want none", m.name, sent)
				}
			}
		})
	}
}

// zeroList reports whether l is the zero List, no items and no next
// position, and passes err on.
func zeroList[T any](l List[T], err error) (bool, error) {
	return l.Items == nil && l.Next == "", err
}

func TestListIssues_RefusesAFilterValueOutsideItsValues(t *testing.T) {
	cases := []struct {
		filter       IssueFilter
		field, value string
	}{
		{IssueFilter{State: "opened"}, "state", "opened"},
		{IssueFilter{Sort: "comments"}, "sort", "comments"},
		{IssueFilter{Direction: "up"}, "direction", "up"},
	}
	for _, forge := range []ForgeType{ForgeTypeGitHub, ForgeTypeGitLab} {
		for _, tc := range cases {
			t.Run(string(forge)+", "+tc.field, func(t *testing.T) {
				srv, rec := listServer(t, forge, nil, 0)
				_, err := forgeClient(t, forge, srv.URL).ListIssues(context.Background(), listRepo, tc.filter, Page{Size: 10})
				if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), tc.field) || !strings.Contains(err.Error(), tc.value) {
					t.Errorf("err = %v, want ErrInvalidRequest naming %s %q", err, tc.field, tc.value)
				}
				if len(rec.all()) != 0 {
					t.Errorf("%d requests sent, want none", len(rec.all()))
				}
			})
		}
	}
}

func TestReadAll_ReadsEveryItem(t *testing.T) {
	for _, read := range pagedReads() {
		for _, max := range []int{250, 1000} {
			t.Run(fmt.Sprintf("%s, max %d", read.name, max), func(t *testing.T) {
				srv, _ := listServer(t, read.forge, read.items(250), 0)
				got, more, err := read.all(forgeClient(t, read.forge, srv.URL), max)
				if err != nil || more || !slices.Equal(got, upTo(250)) {
					t.Errorf("read %d items (more %v, err %v), want the 250 in order", len(got), more, err)
				}
			})
		}
	}
}

func TestReadAll_StopsAtTheMaximum(t *testing.T) {
	for _, read := range pagedReads() {
		for _, max := range []int{1, 100, 249, 250} {
			t.Run(fmt.Sprintf("%s, max %d", read.name, max), func(t *testing.T) {
				srv, _ := listServer(t, read.forge, read.items(250), 0)
				got, more, err := read.all(forgeClient(t, read.forge, srv.URL), max)
				if err != nil || !slices.Equal(got, upTo(max)) || more != (max < 250) {
					t.Errorf("read %d items (more %v, err %v), want the first %d and more %v", len(got), more, err, max, max < 250)
				}
			})
		}
	}
	t.Run("github issues followed only by pull requests", func(t *testing.T) {
		srv, _ := listServer(t, ForgeTypeGitHub, append(jsonItems(1, 3, ghIssueJSON), jsonItems(4, 200, ghPullJSON)...), 0)
		got, more, err := ReadAllIssues(context.Background(), forgeClient(t, ForgeTypeGitHub, srv.URL), listRepo, IssueFilter{}, 3)
		if err != nil || more || !slices.Equal(issueNumbers(got), upTo(3)) {
			t.Errorf("read %v (more %v, err %v), want issues 1 to 3 and no more", issueNumbers(got), more, err)
		}
	})
}

func TestReadAll_ReturnsWhatWasReadWithALaterPagesFailure(t *testing.T) {
	for _, read := range pagedReads() {
		for _, failAt := range []int{2, 1} {
			t.Run(fmt.Sprintf("%s, page %d fails", read.name, failAt), func(t *testing.T) {
				srv, _ := listServer(t, read.forge, read.items(250), failAt)
				got, more, err := read.all(forgeClient(t, read.forge, srv.URL), 1000)
				want := upTo(100 * (failAt - 1))
				if !slices.Equal(got, want) || more {
					t.Errorf("read %d items (more %v), want the %d before the failing page", len(got), more, len(want))
				}
				var e *Error
				if !errors.As(err, &e) || e.Kind != KindStatus || e.Status != http.StatusInternalServerError {
					t.Errorf("err = %v, want the failing page's *Error of status 500", err)
				}
			})
		}
	}
}

func TestReadAll_RefusesAMaximumBelowOne(t *testing.T) {
	for _, read := range pagedReads() {
		for _, max := range []int{0, -5} {
			t.Run(fmt.Sprintf("%s, max %d", read.name, max), func(t *testing.T) {
				srv, rec := listServer(t, read.forge, read.items(5), 0)
				got, _, err := read.all(forgeClient(t, read.forge, srv.URL), max)
				if !errors.Is(err, ErrInvalidRequest) || len(got) != 0 || len(rec.all()) != 0 {
					t.Errorf("read %v with %d requests (err %v), want ErrInvalidRequest and nothing sent", got, len(rec.all()), err)
				}
			})
		}
	}
}

// emptyPagesServer is a forge whose every list page is empty and still names
// a next page. Past ten requests it answers 500, so a read that follows such
// pages fails instead of running on.
func emptyPagesServer(t *testing.T, forge ForgeType) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query()})
		w.Header().Set("Content-Type", "application/json")
		if side := sideRead(r.URL.Path); side != "" {
			_, _ = w.Write([]byte(side))
			return
		}
		if len(rec.all()) > 10 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"message": "too many requests for an empty list"}`))
			return
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if forge == ForgeTypeGitLab {
			gitlabNext(w, r, page+1)
		} else {
			githubNext(w, r, page+1)
		}
		body := "[]"
		if strings.HasSuffix(r.URL.Path, "/check-runs") {
			body = `{"total_count": 0, "check_runs": []}`
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func TestPagedReads_AnEmptyAnswerIsTheLastPage(t *testing.T) {
	for _, read := range pagedReads() {
		t.Run(read.name, func(t *testing.T) {
			srv, rec := emptyPagesServer(t, read.forge)
			c := forgeClient(t, read.forge, srv.URL)
			got, next, err := read.page(c, Page{Size: 2})
			if err != nil || len(got) != 0 || next != "" {
				t.Errorf("page %v next %q (err %v), want no items and no next position", got, next, err)
			}
			before := len(listRequests(rec.all()))
			all, more, err := read.all(c, 1000)
			if err != nil || len(all) != 0 || more {
				t.Errorf("read all %v (more %v, err %v), want no items, no more and no error", all, more, err)
			}
			if sent := len(listRequests(rec.all())) - before; sent != 1 {
				t.Errorf("read all sent %d list requests, want 1", sent)
			}
		})
	}
}

func TestHasNextPage(t *testing.T) {
	cases := []struct {
		name  string
		links []string
		want  bool
	}{
		{"no header", nil, false},
		{"next and last", []string{`<https://api.github.com/r?page=2>; rel="next", <https://api.github.com/r?page=9>; rel="last"`}, true},
		{"last page: prev and first", []string{`<https://api.github.com/r?page=8>; rel="prev", <https://api.github.com/r?page=1>; rel="first"`}, false},
		{"next in a second header line", []string{`<https://api.github.com/r?page=1>; rel="prev"`, `<https://api.github.com/r?page=3>; rel="next"`}, true},
		{"unquoted rel", []string{`<https://api.github.com/r?page=2>; rel=next`}, true},
		{"next is not a substring match", []string{`<https://api.github.com/r?page=2>; rel="nextish"`}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{Header: http.Header{"Link": tc.links}}
			if got := hasNextPage(resp); got != tc.want {
				t.Errorf("hasNextPage = %v, want %v", got, tc.want)
			}
		})
	}
	if hasNextPage(nil) {
		t.Error("hasNextPage(nil) = true, want false")
	}
}

// A check-run position a caller passes back is read only when it holds what
// a first page can have put there: a full commit id on GitHub, a pipeline id
// on GitLab. Any other is refused before a request is sent.
func TestListCheckRuns_RefusesAPositionWhoseHeadOrPipelineIsNotOne(t *testing.T) {
	ref := IssueRef{Repo: Repo{Owner: "o", Name: "r"}, Number: 3, IsPullRequest: true}
	for _, tc := range []struct {
		forge  ForgeType
		extra  string
		refuse bool
	}{
		{ForgeTypeGitHub, "abc", true},
		{ForgeTypeGitHub, strings.Repeat("a", 39), true},
		{ForgeTypeGitHub, strings.Repeat("A", 40), true},
		{ForgeTypeGitHub, strings.Repeat("a", 41), true},
		{ForgeTypeGitHub, strings.Repeat("a", 39) + "/", true},
		{ForgeTypeGitHub, strings.Repeat("0123456789abcdef", 2) + "01234567", false},
		{ForgeTypeGitHub, strings.Repeat("f", 64), false},
		{ForgeTypeGitLab, "0", true},
		{ForgeTypeGitLab, "-1", true},
		{ForgeTypeGitLab, "+5", true},
		{ForgeTypeGitLab, "007", true},
		{ForgeTypeGitLab, "9a", true},
		{ForgeTypeGitLab, "1.5", true},
		{ForgeTypeGitLab, "7", false},
	} {
		t.Run(string(tc.forge)+" "+tc.extra, func(t *testing.T) {
			srv, rec := recordingServer(t, func(r request) (int, string) {
				if tc.forge == ForgeTypeGitHub {
					return http.StatusOK, `{"check_runs": []}`
				}
				return http.StatusOK, `[]`
			})
			var c Client
			scope := threadScope("check_runs", ref)
			if tc.forge == ForgeTypeGitHub {
				c = newTestGitHubClient(Config{APIURL: srv.URL, Token: "tok"})
				scope = githubThreadScope("check_runs", ref)
			} else {
				c = newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
			}
			pos := position{pageScope: withSize(scope, 10), Page: 2, Extra: tc.extra}.String()
			_, err := c.ListCheckRuns(context.Background(), ref, Page{Size: 10, Position: pos})
			sent := len(rec.all())
			if tc.refuse && (!errors.Is(err, ErrInvalidRequest) || sent != 0) {
				t.Errorf("err %v after %d requests; want ErrInvalidRequest and none sent", err, sent)
			}
			if !tc.refuse && (err != nil || sent != 1) {
				t.Errorf("err %v after %d requests; want the page read", err, sent)
			}
		})
	}
}

// GitLab names its next page by a Link header with rel="next" (keyset
// pagination) or by a non-empty X-Next-Page; GitHub by Link only. A page
// with no entry names no next page, whatever the headers say.
func TestGitLabHasNextPage_ReadsLinkAndXNextPage(t *testing.T) {
	const next, prev = `<https://gitlab.example/api/v4/x?page=2>; rel="next"`, `<https://gitlab.example/api/v4/x?page=1>; rel="prev"`
	for _, tc := range []struct {
		name           string
		header         http.Header
		gitlab, github bool
	}{
		{"Link next only", http.Header{"Link": {next}}, true, true},
		{"X-Next-Page only", http.Header{"X-Next-Page": {"2"}}, true, false},
		{"both", http.Header{"Link": {next}, "X-Next-Page": {"2"}}, true, true},
		{"neither", http.Header{}, false, false},
		{"Link prev only", http.Header{"Link": {prev}}, false, false},
		{"X-Next-Page empty", http.Header{"X-Next-Page": {""}}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{Header: tc.header}
			if got := gitlabHasNextPage(resp); got != tc.gitlab {
				t.Errorf("gitlabHasNextPage = %v, want %v", got, tc.gitlab)
			}
			if got := hasNextPage(resp); got != tc.github {
				t.Errorf("hasNextPage = %v, want %v", got, tc.github)
			}
		})
	}

	// A list continues where GitLab names the next page in Link alone.
	issues := []string{`{"iid": 1}`, `{"iid": 2}`, `{"iid": 3}`}
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.record(request{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query()})
		page := r.URL.Query().Get("page")
		w.Header().Set("Content-Type", "application/json")
		switch page {
		case "1":
			w.Header().Set("Link", `<`+r.URL.Path+`?page=2>; rel="next"`)
			fmt.Fprintf(w, "[%s]", strings.Join(issues[:2], ","))
		case "2":
			fmt.Fprintf(w, "[%s]", issues[2])
		default:
			w.Header().Set("Link", `<`+r.URL.Path+`?page=4>; rel="next"`)
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	t.Cleanup(srv.Close)
	c := newTestGitLabClient(Config{APIURL: srv.URL, Token: "tok"})
	repo := Repo{Owner: "g", Name: "p"}
	first, err := c.ListIssues(context.Background(), repo, IssueFilter{}, Page{Size: 2})
	if err != nil || len(first.Items) != 2 || first.Next == "" {
		t.Fatalf("first page = %+v, %v; want two issues and a next position", first, err)
	}
	second, err := c.ListIssues(context.Background(), repo, IssueFilter{}, Page{Size: 2, Position: first.Next})
	if err != nil || len(second.Items) != 1 || second.Next != "" {
		t.Errorf("second page = %+v, %v; want one issue and no next position", second, err)
	}
	if got := rec.all(); len(got) != 2 || got[1].Query.Get("page") != "2" {
		t.Errorf("requests %+v, want pages 1 and 2", got)
	}
	empty := position{pageScope: issuesScopeOf(t, repo, 2), Page: 3}.String()
	third, err := c.ListIssues(context.Background(), repo, IssueFilter{}, Page{Size: 2, Position: empty})
	if err != nil || len(third.Items) != 0 || third.Next != "" {
		t.Errorf("an empty page that names a next = %+v, %v; want no next position", third, err)
	}
}

// issuesScopeOf is the scope of ListIssues of repo with the default filter
// at size.
func issuesScopeOf(t *testing.T, repo Repo, size int) pageScope {
	t.Helper()
	f, err := checkFilter(IssueFilter{})
	if err != nil {
		t.Fatal(err)
	}
	return withSize(issuesScope(repo, f), size)
}
