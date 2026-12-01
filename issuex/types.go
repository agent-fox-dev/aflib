package issuex

import (
	"fmt"
	"strings"
	"time"
)

// Repo names a Git repository across GitHub or GitLab.
// For GitLab, Owner may contain nested group segments (e.g. "group/subgroup").
type Repo struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
	Host  string `json:"host,omitempty"`
}

// String returns "Owner/Name".
func (r Repo) String() string {
	return fmt.Sprintf("%s/%s", r.Owner, r.Name)
}

// Valid reports whether both Owner and Name are non-empty.
func (r Repo) Valid() bool {
	return r.Owner != "" && r.Name != ""
}

// or is r, or def when r is not valid and def is: a call that names no
// repository falls back to the client's own.
func (r Repo) or(def Repo) Repo {
	if !r.Valid() && def.Valid() {
		return def
	}
	return r
}

// IssueRef identifies an issue or pull request in a repository by number.
type IssueRef struct {
	Repo          Repo `json:"repo"`
	Number        int  `json:"number"`
	IsPullRequest bool `json:"is_pull_request"`
}

// String returns "owner/repo#number".
func (r IssueRef) String() string {
	return fmt.Sprintf("%s#%d", r.Repo.String(), r.Number)
}

// URL returns the canonical web URL for the issue or pull request, in the
// URL shape of the one registered forge that recognises its host. A
// reference without a host is github.com's, and a host no forge or more than
// one recognises takes GitHub's shape. The host may start with http:// or
// https://.
func (r IssueRef) URL() string {
	host := strings.TrimSuffix(strings.TrimSpace(r.Repo.Host), "/")
	if host == "" {
		host = "github.com"
	}
	scheme := "https"
	if strings.HasPrefix(host, "http://") {
		scheme = "http"
		host = strings.TrimPrefix(host, "http://")
	} else if strings.HasPrefix(host, "https://") {
		host = strings.TrimPrefix(host, "https://")
	}

	build := githubIssueURL
	if f, ok := forgeOfHost(host); ok && f.IssueURL != nil {
		build = f.IssueURL
	}
	ref := r
	ref.Repo.Host = host
	u := build(ref)
	if rest, ok := strings.CutPrefix(u, "https://"); ok && scheme == "http" {
		u = "http://" + rest
	}
	return u
}

// User represents an account on the forge.
type User struct {
	Login string `json:"login"`
}

// Comment represents an issue comment.
type Comment struct {
	ID        int64     `json:"id,omitempty"`
	Body      string    `json:"body"`
	User      User      `json:"user"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at,omitempty"`
	URL       string    `json:"url,omitempty"`
	HTMLURL   string    `json:"html_url,omitempty"`
}

// Issue represents an issue or pull request metadata.
type Issue struct {
	Number    int        `json:"number"`
	Title     string     `json:"title"`
	Body      string     `json:"body"`
	State     string     `json:"state"`
	URL       string     `json:"url,omitempty"`
	HTMLURL   string     `json:"html_url,omitempty"`
	Author    User       `json:"author"`
	Labels    []string   `json:"labels,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	ClosedAt  *time.Time `json:"closed_at,omitempty"`
	IsPR      bool       `json:"is_pr"`
}

// IssueThread represents an issue and the first page of its comments.
// CommentsNext is the position ListComments continues them at, with a page
// size of 100, and empty when there are no more. CommentsErr is the failure
// of the comment read, the issue being read all the same.
type IssueThread struct {
	Issue        Issue     `json:"issue"`
	Comments     []Comment `json:"comments"`
	CommentsNext string    `json:"comments_next,omitempty"`
	CommentsErr  error     `json:"comments_err,omitempty"`
}

// PullRequest represents a pull request or merge request.
type PullRequest struct {
	Number     int        `json:"number"`
	Title      string     `json:"title"`
	Body       string     `json:"body"`
	State      string     `json:"state"`
	URL        string     `json:"url,omitempty"`
	HTMLURL    string     `json:"html_url,omitempty"`
	Draft      bool       `json:"draft"`
	Merged     bool       `json:"merged"`
	HeadSHA    string     `json:"head_sha"`
	HeadBranch string     `json:"head_branch"`
	BaseBranch string     `json:"base_branch"`
	Author     User       `json:"author"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	ClosedAt   *time.Time `json:"closed_at,omitempty"`
	MergedAt   *time.Time `json:"merged_at,omitempty"`
}

// ChangedFile represents a file modified in a pull request.
type ChangedFile struct {
	Filename  string `json:"filename"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

// PRState represents lightweight pull request state.
type PRState struct {
	Number  int    `json:"number"`
	State   string `json:"state"`
	Merged  bool   `json:"merged"`
	HeadSHA string `json:"head_sha"`
}

// CheckRun represents a CI check run or pipeline job.
type CheckRun struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	Summary    string `json:"summary,omitempty"`
	URL        string `json:"url,omitempty"`
}

// Review represents a pull request review.
type Review struct {
	Author      User      `json:"author"`
	State       string    `json:"state"`
	Body        string    `json:"body"`
	SubmittedAt time.Time `json:"submitted_at"`
}

// Label represents an issue label.
type Label struct {
	Name        string `json:"name"`
	Color       string `json:"color,omitempty"`
	Description string `json:"description,omitempty"`
}

// RepoPermissions represents repository permissions for the authenticated user.
type RepoPermissions struct {
	Push  bool `json:"push"`
	Pull  bool `json:"pull"`
	Admin bool `json:"admin"`
}

// Repository represents repository metadata. Each merge setting is nil when
// the forge's answer does not report it (GitHub reports them only to a
// credential that may administer the repository), and otherwise says
// whether the repository allows that merge method.
type Repository struct {
	FullName         string          `json:"full_name"`
	DefaultBranch    string          `json:"default_branch"`
	Private          bool            `json:"private"`
	Archived         bool            `json:"archived"`
	Permissions      RepoPermissions `json:"permissions"`
	AllowMergeCommit *bool           `json:"allow_merge_commit,omitempty"`
	AllowSquashMerge *bool           `json:"allow_squash_merge,omitempty"`
	AllowRebaseMerge *bool           `json:"allow_rebase_merge,omitempty"`
}

// IssueFilter configures issue list filtering.
type IssueFilter struct {
	State     string   `json:"state,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	Assignee  string   `json:"assignee,omitempty"`
	Sort      string   `json:"sort,omitempty"`
	Direction string   `json:"direction,omitempty"`
}

// CreateIssueRequest specifies parameters for creating an issue.
type CreateIssueRequest struct {
	Title     string   `json:"title"`
	Body      string   `json:"body,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	Assignees []string `json:"assignees,omitempty"`
}

// UpdateIssueRequest specifies the fields an update changes. A nil field is
// left as it is; a set one is sent, an empty value included, so that
// new("") clears the body and new([]string{}) removes every label or
// assignee. State is open or closed.
type UpdateIssueRequest struct {
	Title     *string   `json:"title,omitempty"`
	Body      *string   `json:"body,omitempty"`
	State     *string   `json:"state,omitempty"`
	Labels    *[]string `json:"labels,omitempty"`
	Assignees *[]string `json:"assignees,omitempty"`
}

// check refuses, before anything is sent, an update that sets nothing and a
// state that is neither open nor closed, which no forge could carry.
func (r UpdateIssueRequest) check() error {
	if r.Title == nil && r.Body == nil && r.State == nil && r.Labels == nil && r.Assignees == nil {
		return fmt.Errorf("%w: the update sets nothing: set one or more of title, body, state, labels and assignees", ErrInvalidRequest)
	}
	if r.State != nil && *r.State != "open" && *r.State != "closed" {
		return fmt.Errorf("%w: issue state %q is not one of open, closed", ErrInvalidRequest, *r.State)
	}
	return nil
}

// CreatePullRequestRequest specifies parameters for creating a pull request.
type CreatePullRequestRequest struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	Head  string `json:"head"`
	Base  string `json:"base"`
	Draft bool   `json:"draft,omitempty"`
}

// MergeMethod defines the strategy used when merging a pull request.
type MergeMethod string

const (
	MergeMethodDefault MergeMethod = ""
	MergeMethodMerge   MergeMethod = "merge"
	MergeMethodSquash  MergeMethod = "squash"
	MergeMethodRebase  MergeMethod = "rebase"
)

// MergeOptions specifies parameters for merging a pull request.
type MergeOptions struct {
	Method        MergeMethod `json:"method,omitempty"`
	CommitTitle   string      `json:"commit_title,omitempty"`
	CommitMessage string      `json:"commit_message,omitempty"`
	SHA           string      `json:"sha,omitempty"`
}

// MergeResult contains the result of a pull request merge.
type MergeResult struct {
	Merged  bool   `json:"merged"`
	SHA     string `json:"sha,omitempty"`
	Message string `json:"message,omitempty"`
}
