---
spec_id: "07"
spec_name: "issuex_review_pages_and_label_writes"
title: "Page GitLab lists and reviews as the forge names them, and make label writes faithful"
status: "active"
created_at: "2026-12-01T08:06:43Z"
intent_hash: "3fbd192faa8a9561fb6eb2ad6fac87d9f63b68a27d2e96e9bbbed0b9e32387ad"
contract_hash:
  requirements.json: "48c2b0d5b91d7108d82185f22ad00fb7e266eabb90e9dd890ebde6003ea60c30"
  tasks.json: "3920917f3ff2d85c94c70145d18181eb98c852864bf882223cc7be9985b608a9"
schema_version: 3
source: "docs/prd/04-report-forge-values-faithfully-and-forge-neutrally.md"
---

# Page GitLab lists and reviews as the forge names them, and make label writes faithful

## Intent

A consumer of `issuex` should be able to page a forge's lists and write its
labels without knowing which forge it talks to. Today a GitLab list stops
where GitLab names its next page only in a `Link` header, a GitLab review
listing names a next page that holds nothing, GitHub's unsubmitted reviews
are passed on, removing a label from an issue that does not exist succeeds,
and ensuring an existing label first tries to create it. This package makes
every GitLab list continue wherever GitLab says it continues, gives reviews
one set of states and GitLab's review pages the shape a consumer's page
takes, and makes the label writes report what the forge says, so that a
consumer maps `issuex`'s answers to its own and never decodes a forge's
answer itself.

## Goals

1. A GitLab list continues to its next page when the forge names one either by
   a `Link` header with `rel="next"` or by a non-empty `X-Next-Page` header.
2. Review states come from one fixed set of values, the same for GitHub and
   GitLab; a GitHub review its author has not submitted is never returned.
3. The pages of GitLab reviews hold approvals first and are then filled up with
   notes, and no page names a next page that would hold nothing.
4. Removing a label from an issue that does not exist fails with a not-found
   failure; removing a label an existing issue does not carry succeeds.
5. Ensuring a label that already exists sends no create request, and a label's
   colour is six lower-case hex digits on both forges.
6. Parley spec 66 (`forge_client_through_issuex`) can map every review, page
   and label value its read and write routes answer from `issuex`'s values.

## Non-goals

- **Package 06 (`issuex_faithful_forge_values`)**, the first half of PRD 04:
  repository merge settings, permissions and visibility, issue and pull
  request states, GitLab comments' id and update time, changed files and
  check runs.
- **Changes to Parley.** Requiring the new aflib version in Parley's spec 66
  is Parley's.
- **Differences a consumer maps itself**: a time the forge did not give being
  the zero `time.Time` (an approval's time among them).
- **The header that carries the credential.** Each adapter keeps its own.
- **GitHub's pages.** The GitHub adapter keeps reading `Link` only.
- **New operations, new forges, webhook deliveries, request rules and failure
  kinds.** They are PRD 03's and do not change.
- **The text limits and the GitLab assignees rule.** Parley spec 68 moves them;
  they do not change here.

## Background

`issuex` v0.10.0 (`d93d61f`, PRD 03, specs 02 to 05) pages every list and
makes its writes exact. Parley's spec 66 routes every forge request of the
hub through it, and its Design Decision 6 makes the hub's response bodies the
contract: a value the hub answers today which `issuex` does not give blocks
the task that needs it. Package 06 brings the repository, state, comment,
file and check-run values to the hub's; this package does the same for the
pages, the reviews and the label writes (`parley/internal/forge/github.go`,
`gitlab.go`, `label_write.go` against `issuex/github*.go` and
`issuex/gitlab*.go`).

What `issuex` does today:

- **GitLab pages.** `gitlabHasNextPage` (`issuex/gitlab_issues.go`) reads only
  `X-Next-Page`; GitLab's keyset pagination, and Parley's fake forge
  (`parley/internal/forge/forgetest`), name the next page only in `Link`.
- **Reviews.** The GitHub adapter keeps `pending` reviews, which their authors
  have not submitted; the hub leaves them out. The GitLab adapter ends the
  approvals on a page of their own and names a next page in the notes phase
  even when the merge request has no note, so a caller reads one extra empty
  page; the hub fills the page on which the approvals end with notes, and names
  no next page when nothing follows.
- **Label writes.** GitHub's `RemoveLabel` treats every 404 as success, so
  removing a label from an issue that does not exist succeeds; the hub answers
  `404 forge_not_found` then. `EnsureLabel` posts a create first and reads the
  label when the forge says it exists; the hub reads first, so an existing label
  is answered without a write, also for a credential that may not create labels.
  A label read from GitLab keeps GitLab's leading `#` in its colour; the hub
  answers six lower-case hex digits without it.

The checks are `go test ./... -count=1` and `golangci-lint run ./...`;
`make check` runs `fmt`, `vet`, `lint` and `test-short`.

## Requirements

### GitLab pages

Every paged read of the GitLab adapter (issues, comments, changed files, check
runs, review notes) names a next position when GitLab's answer names a next
page by a `Link` header with `rel="next"` or by a non-empty `X-Next-Page`
header, and when the page held at least one entry; otherwise none. The GitHub
adapter keeps reading `Link` only.

### Review states

`ListReviews` reports `State` as `approved`, `changes_requested`, `commented`
or `dismissed`. On GitHub, a review in state `pending` is left out once the
page is read, so a page may hold fewer reviews than its size; the next
position is named as the forge names it.

### GitLab review pages

On GitLab, with page size S, the approvals, which GitLab gives in one answer
without a time, come first, in the forge's order, S per page. On the page where
the approvals end with L places left (0 < L ≤ S, L = S when there is no
approval), the rest of the page is filled with notes from the first note page
of size L, and the notes then continue in pages of size L, so no page holds
more than S reviews; a next position is named when the forge names a next note
page. When the approvals fill their last page exactly (L = 0), the next
position is named only when the merge request has at least one note, and the
notes then continue in pages of size S. A note is a review in state
`commented`, at its creation time; the notes GitLab writes itself are left out
once the page is read, so a page may hold fewer than its size. A review without
a time (an approval) has the zero time.

### Removing a label

`RemoveLabel` on GitHub succeeds when the issue exists and does not carry the
label, and fails with the forge's not-found failure (`*Error` of `KindStatus`,
status 404, `IsNotFound` true) when the issue does not exist. A failure of the
read that tells the two apart is that read's failure. On GitLab removing a
label stays one update.

### Ensuring a label

`EnsureLabel` reads the label first. A label that exists is returned with
"existed" true and no create request is sent. A label that does not exist (the
read fails with 404) is created and returned with "existed" false. When the
create fails because the label exists (a concurrent create: GitHub's 422
`already_exists`, GitLab's 409 or 400 "already exists"), the label is read
again and returned with "existed" true; if that read finds no label, the
create's failure is returned. Every other failure of a read or the create is
returned as it is. A label's `Color` is six lower-case hex digits without `#`
on both forges, and `Description` is `""` when the forge gives none.

### Flows

- **Pull request reviews on GitLab.** A client reads a merge request with one
  approval and three notes, at page size 2, through `ListReviews` against the
  test forge, which names next pages only by `Link`; the consumer reads the
  reviews as [approval, note 1], [note 2], [note 3] with no position after the
  last page.
- **Ensuring an existing label.** A server ensures a label that exists, with a
  credential that may read labels but not create them; it receives the label,
  with "existed" true and its colour without `#`, and the forge receives no
  create request.

## Design Decisions

1. GitLab's review pages take the hub's shape, because a consumer's page
   (`limit`, `next_cursor`) is one `issuex` page and a page that names a next
   page holding nothing is an extra request for every caller.
2. Ensure label reads before it creates, so a credential that may read labels
   but not create them is answered for an existing label, and an existing
   label costs one request instead of a refused create and a read.
3. One vocabulary for review states, and it is Parley's (PRD §12 and its
   response types), as package 06 takes it for states, statuses and
   conclusions.
4. PRD 04 is written as two packages, 06 and this one; this one comes second
   because its review states join 06's vocabulary and both change the same
   adapters' pull-request reads. The release, v0.11.0, follows this package.
5. A GitHub review in a state other than approved, changes_requested,
   commented and dismissed is left out as a pending one is: it is not a
   submitted review a consumer's set of states can name, so none outside the
   set is ever returned.
6. When the approvals fill their last page exactly, "the merge request has at
   least one note" counts every note GitLab answers, system notes included:
   the forge's answer is what tells, so the next page may then hold no review
   once its system notes are left out, as any notes page may.
7. GitHub's `RemoveLabel` reads the issue only after the delete is answered
   404, so removing a label the issue carries stays one request; the read is
   `GET /repos/{owner}/{repo}/issues/{number}`.
8. `EnsureLabel` reads the label by its name (`GET
   /repos/{owner}/{repo}/labels/{name}` on GitHub, `GET
   /projects/{id}/labels/{name}` on GitLab). A colour read from either forge
   has a leading `#` removed and its letters lower-cased.

## Dependencies

- `.specs/03_issuex_paged_reads_and_writes` (all 5 tasks done): its paged reads
  and positions are the ones whose pages change, and its exact writes are the
  label writes changed here.
- `.specs/04_issuex_forge_registry` (all 4 tasks done): the adapters it
  registers are the ones changed.
- `.specs/06_issuex_faithful_forge_values`: the first half of PRD 04, whose
  vocabularies the review states join and whose GitLab reads (comments,
  changed files, check runs) this package's pages continue.
- Parley spec 66 (`parley/.specs/66_forge_client_through_issuex`, active, task 1
  of 5 blocked): the consumer whose contract the values here are taken from.
- Parley PRD §12 (`parley/docs/prd/12_forge.md`) and the hub's response types
  (`parley/internal/forge/types.go`): the source of the vocabularies adopted.

## Verified External API

Standard library only; no new symbol is used.

## Glossary

- **position**: the opaque value a paged read returns to continue at the next
  page; for a GitLab review listing it carries the phase and the size of the
  note pages.
- **approval phase**: the pages of a GitLab review listing that hold
  approvals, before the notes.
- **note page**: one page of GitLab's notes of a merge request, as the forge
  pages them, at the size the review listing asks for.
