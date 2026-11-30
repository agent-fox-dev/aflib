# 03. Page every list and make writes exact

**Status:** accepted
**Date:** 2026-11-30
**Related:** [PRD 03](../prd/03-make-issuex-embeddable-in-a-server.md),
[ADR 01](01-ship-a-command-for-the-forge-client.md),
[ADR 02](02-build-the-forge-client-from-explicit-configuration.md)

## Context

After ADR 02 an `issuex` client is built from an explicit `Config` and sends
every request under one set of rules. Its lists and writes were still those
of a command line. `ListIssues` read up to `IssueFilter.Limit` issues and
answered `Incomplete`. `ListComments` read up to 5 pages of 100. The pull
request's files, check runs and reviews were read whole, up to 30 pages.
Nothing returned a position to continue from. A server that answers its own
callers page by page could not use those lists.

The writes did not say exactly what they changed. `UpdateIssueRequest` had
`omitempty` fields, so an update could not clear a body or remove every
label; ADR 01 names that limit. Owners, names and labels went into GitHub
paths unescaped, or through `url.PathEscape`, which leaves `.` and `..` as
path segments. Neither adapter refused a body the forge would refuse.
`CreateLabel` treated "already exists" as success and returned nothing.

## Decision

**Every list is a read of one page.** `ListIssues`, `ListComments`,
`ListChangedFiles`, `ListCheckRuns` and `ListReviews` take an
`issuex.Page{Size, Position}` and return an `issuex.List[T]{Items, Next}`.
They replace the whole-list methods; there is no second, unpaged form.

- **Sizes.** A size is 1 to 100. There is no default, so a caller never gets
  a page it did not ask for: 0 is refused like any size outside the range.
- **Positions.** A position is opaque and continues only the read that
  returned it: the same operation, repository, number, filter and page size.
  Both forges page by page number, and a page number means nothing under
  another size, so the size is part of what a position is bound to. Any
  other use is `ErrInvalidRequest`, and so is a string that is not a
  position. A position carries a short SHA-256 digest of itself. The digest
  is not a secret; it only tells an edited position from one a read
  returned.
- **Check runs.** They are those of the head revision the first page read,
  and later pages read that revision even when the head has moved.
- **Filters.** A `state`, `sort` or `direction` outside its values is refused
  before anything is sent. The forges answer an unknown value in different
  ways, so none is passed through.

**Each list has a read-all form bounded by its caller.** `ReadAllIssues`,
`ReadAllComments`, `ReadAllChangedFiles`, `ReadAllCheckRuns` and
`ReadAllReviews` follow positions until the last page or the caller's
maximum. They say whether items remained only when they saw one: at the
maximum they read on until one further item or the last page. They replace
`IssueList.Incomplete`, `CommentList.Truncated` and `IssueFilter.Limit`. A
failure on a later page returns the items read so far with the failure.

**`ReadIssue` is one issue request and one comment request.** It returns the
first page of 100 comments and `IssueThread.CommentsNext`, not up to 500
comments and `Truncated`. A caller that wants more continues with the
position.

**An update sets or leaves each field.** `UpdateIssueRequest`'s fields are
pointers. A nil field is left as it is, and a set field is sent, an empty
value included. An update that sets nothing is refused before anything is
sent, and so is a state other than `open` or `closed`. GitLab does not take
assignees by name, so its adapter does not send them. An update that sets
only assignees there is `ErrUnsupportedForge`: the forge, not the request, is
what cannot do it.

**No value changes a request path.** Every owner, repository name and label
in a path is escaped with one helper: `url.PathEscape`, with a value `.` or
`..` as `%2E` or `%2E%2E`.

**A body the forge would refuse is not sent.** A body or comment longer than
the forge's limit, counted in Unicode code points, is a `*BodyLimitError`
naming the field, its length and the limit. The limits are 65,536 on GitHub
and 1,000,000 on GitLab, its documented limit; 1,048,576 was used before.

**`EnsureLabel` replaces `CreateLabel`.** When the label exists, it returns the
existing label unchanged and says that it existed. The new name says what the
call does in that case. Of two concurrent creators, both get the same label.

## Consequences

- The limits ADR 01 names are lifted. `issue --edit --body ""` clears a body.
  The command still removes labels one by one with `--remove-label`, and
  still does not send assignees to GitLab, with the `assignees_ignored`
  warning.
- The command reads through the read-all forms: `--limit` issues, 500
  comments, and 3,000 checks, reviews and files (the bound the former 30
  pages of 100 gave). Its envelopes are unchanged. A thread with more than
  one page of comments costs more comment requests than before, because the
  read-all form starts again at the first page: one more up to 500
  comments, and two more past 500, the re-read of the first page and the
  page read to see whether a further comment exists. A thread of 600
  comments took 5 comment requests before and takes 7 now.
- GitLab's changed files are read from the paged `merge_requests/:iid/diffs`
  instead of the unpaged `changes`.
- GitLab's reviews stay its approvals, then its notes, oldest first. The
  approvals come from one unpaged answer. If they change between two pages,
  an approver can be listed twice or skipped.
- The API breaks again, within v0. `ReadChangedFiles`, `GetCIChecks`,
  `GetPRReviews`, `CreateLabel`, `IssueList`, `CommentList`,
  `IssueFilter.Limit` and `IssueThread.Truncated` are removed. `spec` and
  `agent-fox` move when they upgrade aflib.
