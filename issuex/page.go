package issuex

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// maxPageSize is the largest page a paged read asks for, the largest page
// GitHub and GitLab answer.
const maxPageSize = 100

// Page asks a paged read for one page: Size items, from 1 to 100,
// at Position, the Next of the page before, or the first page when Position
// is empty. There is no default size: a Size outside 1 to 100 is
// ErrInvalidRequest, and nothing is sent.
type Page struct {
	Size     int
	Position string
}

// List is one page of a list: its Items, in the forge's order, and Next,
// the position of the page that follows, empty on the last page. Next is
// opaque: it continues only the read that returned it, for the same
// repository, number, filter and page size; any other use is
// ErrInvalidRequest.
type List[T any] struct {
	Items []T
	Next  string
}

// pageScope is what a position is bound to: the read, its repository, its
// thread, its filter and its page size. GitHub and GitLab page by page
// number, so a page number means nothing for another read or another size.
type pageScope struct {
	Op     string `json:"o"`
	Host   string `json:"h,omitempty"`
	Owner  string `json:"w"`
	Name   string `json:"n"`
	Number int    `json:"i,omitempty"`
	PR     bool   `json:"r,omitempty"`
	Filter string `json:"f,omitempty"`
	Size   int    `json:"s"`
}

// position is a place in a list: the forge's page number, and a value a read
// carries from its first page to the next, such as the commit whose check
// runs it lists.
type position struct {
	pageScope
	Page  int    `json:"p"`
	Extra string `json:"x,omitempty"`
}

// positionDigest is how many bytes of a position's SHA-256 it carries. The
// digest is no secret: it only tells a position that was edited, or a string
// that never was one, from one a read returned.
const positionDigest = 8

var positionEncoding = base64.RawURLEncoding.Strict()

// String is the position as List.Next carries it.
func (p position) String() string {
	body, _ := json.Marshal(p)
	sum := sha256.Sum256(body)
	return positionEncoding.EncodeToString(append(body, sum[:positionDigest]...))
}

// next is the position of the page after p, or "" when the forge reported
// none or when its answer for p held no entries at all: a forge that kept
// naming a next page after an empty one would otherwise be read without end.
// entries counts the answer as the forge sent it, so a page whose entries were
// all left out, such as one of GitHub's pull requests only, still has a next.
func (p position) next(entries int, more bool) string {
	if entries == 0 || !more {
		return ""
	}
	p.Page++
	return p.String()
}

// startPage checks page against the read scope describes and returns where
// it starts: the first page, or the one its position names.
func startPage(scope pageScope, page Page) (position, error) {
	if page.Size < 1 || page.Size > maxPageSize {
		return position{}, fmt.Errorf("%w: page size %d is outside 1 to %d", ErrInvalidRequest, page.Size, maxPageSize)
	}
	scope.Size = page.Size
	if page.Position == "" {
		return position{pageScope: scope, Page: 1}, nil
	}
	p, ok := decodePosition(page.Position)
	switch {
	case !ok:
		return position{}, fmt.Errorf("%w: the page position is not one a paged read returned", ErrInvalidRequest)
	case p.Size != scope.Size && withSize(p.pageScope, scope.Size) == scope:
		return position{}, fmt.Errorf("%w: the page position was returned for a page size of %d, not %d", ErrInvalidRequest, p.Size, scope.Size)
	case p.pageScope != scope:
		return position{}, fmt.Errorf("%w: the page position was returned for another list", ErrInvalidRequest)
	}
	return p, nil
}

func withSize(s pageScope, size int) pageScope {
	s.Size = size
	return s
}

func decodePosition(s string) (position, bool) {
	raw, err := positionEncoding.DecodeString(s)
	if err != nil || len(raw) <= positionDigest {
		return position{}, false
	}
	body, digest := raw[:len(raw)-positionDigest], raw[len(raw)-positionDigest:]
	sum := sha256.Sum256(body)
	if !bytes.Equal(sum[:positionDigest], digest) {
		return position{}, false
	}
	var p position
	if json.Unmarshal(body, &p) != nil || p.Page < 1 {
		return position{}, false
	}
	return p, true
}

// repoScope is the scope of the read op of repo's lists.
func repoScope(op string, repo Repo) pageScope {
	return pageScope{Op: op, Host: repo.Host, Owner: repo.Owner, Name: repo.Name}
}

// threadScope is the scope of the read op of a thread's lists.
func threadScope(op string, ref IssueRef) pageScope {
	s := repoScope(op, ref.Repo)
	s.Number, s.PR = ref.Number, ref.IsPullRequest
	return s
}

// issuesScope is the scope of ListIssues of repo with the filter f, already
// checked.
func issuesScope(repo Repo, f IssueFilter) pageScope {
	s := repoScope("issues", repo)
	s.Filter = strconv.Quote(f.State) + " " + strconv.Quote(f.Sort) + " " + strconv.Quote(f.Direction) + " " +
		strconv.Quote(strings.Join(f.Labels, ",")) + " " + strconv.Quote(f.Assignee)
	return s
}

// checkFilter is f with its defaults (open, created, desc) filled in, or
// ErrInvalidRequest naming the field whose value is none of its own: the
// forges answer an unknown value differently, so none is sent.
func checkFilter(f IssueFilter) (IssueFilter, error) {
	fields := []struct {
		name  string
		value *string
		of    []string
	}{
		{"state", &f.State, []string{"open", "closed", "all"}},
		{"sort", &f.Sort, []string{"created", "updated"}},
		{"direction", &f.Direction, []string{"desc", "asc"}},
	}
	for _, field := range fields {
		if *field.value == "" {
			*field.value = field.of[0]
		}
		if !slices.Contains(field.of, *field.value) {
			return IssueFilter{}, fmt.Errorf("%w: issue filter %s %q is not one of %s", ErrInvalidRequest, field.name, *field.value, strings.Join(field.of, ", "))
		}
	}
	return f, nil
}

// readAllPageSize is the page size of the read-all forms.
const readAllPageSize = maxPageSize

// readAll follows the positions of read from the first page until the last
// page or max items. At max it reads on only until it sees one further item
// or the last page, and reports more only when it saw one. A page that fails
// ends the read with the items before it and the failure.
func readAll[T any](max int, read func(Page) (List[T], error)) ([]T, bool, error) {
	if max < 1 {
		return nil, false, fmt.Errorf("%w: a maximum of %d items; read at least 1", ErrInvalidRequest, max)
	}
	var items []T
	page := Page{Size: readAllPageSize}
	for {
		l, err := read(page)
		if err != nil {
			return items, false, err
		}
		for _, item := range l.Items {
			if len(items) == max {
				return items, true, nil
			}
			items = append(items, item)
		}
		if l.Next == "" {
			return items, false, nil
		}
		page.Position = l.Next
	}
}

// ReadAllIssues reads the issues of repo the filter selects, through
// ListIssues, until the last page or max issues, and reports whether more
// remained. It reads on at max only until it sees one further issue or the
// last page, so more is true only when one was seen. A page after the first
// that fails ends the read with the issues read before it, false, and the
// failure. A max below 1 is ErrInvalidRequest, and nothing is sent.
func ReadAllIssues(ctx context.Context, c Client, repo Repo, filter IssueFilter, max int) ([]Issue, bool, error) {
	return readAll(max, func(p Page) (List[Issue], error) { return c.ListIssues(ctx, repo, filter, p) })
}

// ReadAllComments reads the comments of the issue or pull request ref,
// oldest first, through ListComments, as ReadAllIssues reads issues.
func ReadAllComments(ctx context.Context, c Client, ref IssueRef, max int) ([]Comment, bool, error) {
	return readAll(max, func(p Page) (List[Comment], error) { return c.ListComments(ctx, ref, p) })
}

// ReadAllChangedFiles reads the files a pull request changes, through
// ListChangedFiles, as ReadAllIssues reads issues.
func ReadAllChangedFiles(ctx context.Context, c Client, ref IssueRef, max int) ([]ChangedFile, bool, error) {
	return readAll(max, func(p Page) (List[ChangedFile], error) { return c.ListChangedFiles(ctx, ref, p) })
}

// ReadAllCheckRuns reads the check runs of a pull request's head revision,
// through ListCheckRuns, as ReadAllIssues reads issues. Every page is of the
// revision the first page read, however the head moves meanwhile.
func ReadAllCheckRuns(ctx context.Context, c Client, ref IssueRef, max int) ([]CheckRun, bool, error) {
	return readAll(max, func(p Page) (List[CheckRun], error) { return c.ListCheckRuns(ctx, ref, p) })
}

// ReadAllReviews reads the reviews of a pull request, oldest first, through
// ListReviews, as ReadAllIssues reads issues.
func ReadAllReviews(ctx context.Context, c Client, ref IssueRef, max int) ([]Review, bool, error) {
	return readAll(max, func(p Page) (List[Review], error) { return c.ListReviews(ctx, ref, p) })
}
