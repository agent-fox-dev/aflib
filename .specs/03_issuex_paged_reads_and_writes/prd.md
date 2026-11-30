---
spec_id: "03"
spec_name: "issuex_paged_reads_and_writes"
title: "Read issuex lists a page at a time and make its writes exact"
status: "active"
created_at: "2026-11-30T17:31:33Z"
intent_hash: "9594d93edb4d8666558592e8caea0006fcb0fbd3d31f34cba7a5ccb81bd64e86"
contract_hash:
  requirements.json: "9fd153a034a9a8324a79aae9542253449e3e5baa513cb626bd75747106acf1e5"
  tasks.json: "961f7881fb7a43307a073b58dfb9e98371cadb79132de5865434f581c2fc7192"
schema_version: 3
source: "docs/prd/03-make-issuex-embeddable-in-a-server.md"
---

# Read issuex lists a page at a time and make its writes exact

## Intent

A server that answers its own callers page by page cannot use a forge client
that reads every list whole, and a client that cannot clear a field or that
lets a label change a request's path is not one a server can put behind its
API. This package makes every list of `issuex` a read of one page with a
position to continue from, with a bounded read-all form for callers that want
the whole list, and makes its writes say exactly what they change: an update
sets or leaves each field, a value in a path never changes the path, a body
over the forge's limit is refused before it is sent, and creating a label that
exists answers the label that is there.

## Goals

1. Issues, an issue's comments, a pull request's changed files, check runs and
   reviews are read one page at a time, with a page size from 1 to 100 and an
   opaque position that continues at the next page.
2. Each paged read has a read-all form that stops at the last page or at a
   maximum the caller gives, and says whether items remained.
3. An issue update can clear the body, remove every label and remove every
   assignee.
4. A label `.`, `..` or `type/bug` reaches the forge as that label; a body
   longer than the forge's limit is refused before anything is sent; the
   GitLab limit is 1,000,000.
5. `cmd/issue` keeps every form and flag it documents today on the changed
   methods, and its edit form can clear a body.

## Non-goals

- **The forge registry.** Where a forge's body limit and its "assignees by
  name" fact are registered is package 04, `issuex_forge_registry`; here they
  are what the GitHub and GitLab adapters do.
- **Webhook deliveries.** Package 05, `issuex_webhook_deliveries`.
- **Resolving GitLab assignees by user id.** The forge does not take
  assignees by name; a lookup is a later change.
- **New operations.** No milestones, projects, releases, locking or review
  submission. The whole-list methods are replaced, not added to.
- **New flags on `cmd/issue`.** No flag that removes every label or every
  assignee; the command's flags are today's.
- **Migrating `spec` and `agent-fox`.** In their own repositories.

## Background

After package 02 a client is built by `issuex.New` from a `Config`, sends
every request under the shared request rules and fails with an `*issuex.Error`
of one kind. In the area of this package it still behaves as it was imported:

- **Lists.** `ListIssues` (`issuex/github_issues.go`,
  `issuex/gitlab_issues.go`) takes `IssueFilter.Limit` (default 100) and
  answers `IssueList.Incomplete`; `ListComments` reads up to 5 pages of 100
  and answers `CommentList.Truncated`; `ReadChangedFiles`, `GetCIChecks` and
  `GetPRReviews` (`issuex/github_pr.go`, `issuex/gitlab_mr.go`) read every
  page through `fetchPages`, at most 30; nothing returns a position.
  `ReadIssue` returns the issue with those comments in an `IssueThread`.
- **Updates.** `UpdateIssueRequest` has `omitempty` strings and slices, so an
  update cannot clear a body or every label (ADR 01 names the limit); the
  GitLab adapter never sends assignees.
- **Paths.** GitHub paths take owner and name unescaped
  (`fmt.Sprintf("/repos/%s/%s/…")`); a label goes through `url.PathEscape`,
  which leaves `.` and `..` as path segments. GitLab escapes the project path
  with `projectPath` and sends labels in the body.
- **Limits.** `GitHubMaxBodyLength` 65,536 and `GitLabMaxBodyLength` 1,048,576
  (`issuex/bodylimit.go`); GitLab documents 1,000,000. Nothing in `issuex`
  refuses a long body; `cmd/issue` measures it itself against
  `issuex.MaxBodyLength`.
- **Labels.** `CreateLabel` returns only an error and treats "already exists"
  as success.
- **The command.** `cmd/issue/call.go` lists with `ListIssues` and
  `--limit`, reads a thread with `ReadIssue`, a pull request's checks,
  reviews and files with the three whole-list methods, edits with
  `UpdateIssue`, and creates a label with `CreateLabel`.

## Requirements

### Paged reads

List issues, list an issue's comments (oldest first), list a pull request's
changed files, list a pull request's check runs and list a pull request's
reviews (oldest first) each take a page size from 1 to 100 and an optional
position, and return the page and the next position, or none on the last
page.

- A position is opaque and valid only for the same operation, repository,
  number and filter; any other use, and a size outside 1 to 100, fail with
  `ErrInvalidRequest` before anything is sent.
- A page holds at most the page size and may hold fewer before the last page,
  because pull requests are left out of the issue list and GitLab's system
  notes out of the comments.
- The check runs are those of the head revision the first page read; later
  pages read that revision even when the head has moved.
- The issue list never holds pull requests and takes `state` (`open`,
  `closed`, `all`; default `open`), `sort` (`created`, `updated`; default
  `created`), `direction` (`asc`, `desc`; default `desc`), `labels` (an issue
  carries all of them) and `assignee` (a login). Another value of `state`,
  `sort` or `direction` fails with `ErrInvalidRequest` before anything is
  sent.
- Each has a read-all form that follows positions until the last page or a
  maximum number of items the caller gives, and says whether it stopped at
  the maximum with items remaining. A failure on a later page returns the
  items read so far with the failure.

The whole-list methods of today's `Client` are replaced by these. `ReadIssue`
returns the issue with the first page of 100 comments and the position that
continues them.

### Writes

- **Update issue.** Title, body, state, labels and assignees are each left
  alone or set: an empty body clears it, an empty label list removes every
  label, an empty assignee list removes every assignee; an update that sets
  nothing fails with `ErrInvalidRequest` before anything is sent. On GitLab,
  which does not take assignees by name, they are not sent, and an update
  that sets only assignees fails with `ErrUnsupportedForge` before anything
  is sent.
- **Paths.** The owner, name and label in a request path are escaped so that
  no value changes the path's structure: a label `.`, `..` or `type/bug`
  reaches the forge as that label.
- **Body limit.** A body or comment longer than the forge's limit, counted in
  Unicode code points, fails before anything is sent, naming the field, its
  length and the limit. The limits are 65,536 on GitHub and 1,000,000 on
  GitLab.
- **Ensure label.** Creating a label that exists answers the existing label,
  unchanged, and says it existed; of two concurrent creators, both get the
  same label.

### The issue command

`cmd/issue` lists through the read-all form with `--limit` as its maximum,
reads a thread's comments through the read-all form up to 500, reads a pull
request's checks, reviews and files through the read-all forms, and sends
`--edit --body ""` as an update that clears the body. Every envelope it
writes is today's.

### Flows

- **A server reads a page.** A server lists a repository's issues with size
  2, gets two issues and a position, lists again with the position and gets
  the rest and no position.
- **The command keeps working.** `issue` run with `GITHUB_TOKEN` set updates
  an issue with an empty body and lists issues through the read-all form,
  with the envelope it writes today.

## Design Decisions

1. Lists are paged only, with a read-all form bounded by the caller, which
   replaces `IssueList.Incomplete`, `CommentList.Truncated` and
   `IssueFilter.Limit`.
2. The GitLab body limit is 1,000,000, GitLab's documented limit (the user's
   decision).
3. The new names are `issuex.Page` (size and position), `issuex.List[T]`
   (items and next position), the `Client` methods `ListIssues`,
   `ListComments`, `ListChangedFiles`, `ListCheckRuns` and `ListReviews`, the
   functions `ReadAllIssues`, `ReadAllComments`, `ReadAllChangedFiles`,
   `ReadAllCheckRuns` and `ReadAllReviews`, `Client.EnsureLabel`, the
   sentinel `ErrInvalidRequest` and `*issuex.BodyLimitError`.
   `ReadChangedFiles`, `GetCIChecks`, `GetPRReviews`, `CreateLabel`,
   `IssueList` and `CommentList` are removed.
4. There is no default page size: a size of 0 is refused like any other size
   outside 1 to 100, so a caller never gets a page it did not ask for.
5. A read-all form reports that items remained only when it saw one: at the
   maximum it reads on until it finds a further item or the last page, as
   today's `ListIssues` does for `Incomplete`.
6. `ReadIssue` returns the first page of 100 comments and
   `IssueThread.CommentsNext` instead of up to 500 comments and `Truncated`:
   a thread is one issue request and one comment request, and a caller that
   wants more continues with the position (Parley's FRG-FR-013).
7. A `state`, `sort` or `direction` outside its values is refused before
   anything is sent rather than passed to the forge, whose answers to an
   unknown value differ.
8. An update that sets only assignees on a forge that does not take them by
   name fails with `ErrUnsupportedForge`, naming the forge: the forge, not
   the request, is what cannot do it.
9. `EnsureLabel` replaces `CreateLabel` rather than changing what it
   returns, because the name now says what it does when the label exists.
10. A pull request's checks, reviews and files are read by the command up to
    3,000 items each, the bound today's 30 pages of 100 gave.

## Dependencies

- `.specs/02_issuex_explicit_client` (active, no task done yet):
  `issuex.New`, the shared request rules and `*issuex.Error` are what these
  operations run on.
- ADR 01 (`docs/adr/01-ship-a-command-for-the-forge-client.md`): the limits
  it names (no clearing update) are lifted.

## Verified External API

Read in the Go 1.27 standard library: `net/url.PathEscape`. The forges' REST
endpoints for reading one label by name are **unverified**; the requirements
name them as assumed.

## Glossary

- **position**: the opaque value a paged read returns to continue at the
  next page.
- **read-all form**: the function that follows positions for a caller, up to
  a maximum.
- **adapter**: the code of one forge behind the forge-neutral client.
