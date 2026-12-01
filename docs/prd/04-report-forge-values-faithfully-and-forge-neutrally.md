# Report forge values faithfully and forge-neutrally

## Intent

A consumer of `issuex` should be able to answer what a forge says without
knowing which forge said it. Today `issuex` fills in a value the forge did not
give (a merge setting, a permission), drops a value the forge gives (a GitLab
comment's id, a renamed file), and passes some values on in one forge's own
vocabulary while it translates the same value for the other (check-run
statuses, pull-request states). A consumer with a fixed response contract, such
as Parley's hub, then either changes its contract or keeps forge-specific code
beside `issuex`, which is what `issuex` exists to remove. This package makes
every value `issuex` returns either what the forge said, in one vocabulary for
every forge, or explicitly absent, so that a consumer maps `issuex`'s values to
its own types and never decodes a forge's answer itself.

## Goals

1. A repository read reports each merge setting (merge commit, squash, rebase)
   as allowed, not allowed or not reported, and reports "not reported" when
   and only when the forge's answer does not give it, on GitHub and on GitLab.
2. A GitLab comment carries the note's id and its last update time, as a
   GitHub comment does.
3. Issue states, pull-request states, changed-file statuses, check-run
   statuses and conclusions, and review states each come from one fixed set of
   values, the same set for GitHub and GitLab, listed in this PRD; no value
   outside its set is ever returned.
4. A renamed file is reported as `renamed` and a copied file as `added`, on
   both forges.
5. A GitLab list continues to its next page when the forge names one either by
   a `Link` header with `rel="next"` or by a non-empty `X-Next-Page` header.
6. The pages of GitLab reviews hold approvals first and are then filled up with
   notes, and no page names a next page that would hold nothing.
7. Removing a label from an issue that does not exist fails with a not-found
   failure; removing a label an existing issue does not carry succeeds.
8. Ensuring a label that already exists sends no create request.
9. Parley spec 66 (`forge_client_through_issuex`) can map every value its read
   and write routes answer from `issuex`'s values, except GitLab's
   `permissions.pull` (Design Decision 2).

## Non-goals

- **Changes to Parley.** Requiring the new aflib version in Parley's spec 66,
  and the erratum it needs for GitLab's `permissions.pull`, are Parley's.
- **Differences a consumer maps itself**, because they carry no information
  `issuex` loses: a list of labels that is nil instead of empty, a time the
  forge did not give being the zero `time.Time`, a check run's conclusion being
  `""` while it is not completed, GitHub's `Comment.URL` being the API address
  while `Comment.HTMLURL` is the web page.
- **The header that carries the credential.** Each adapter keeps its own
  (GitHub `Authorization: Bearer`, GitLab `PRIVATE-TOKEN`); Parley's spec 66
  Design Decision 9 accepts it.
- **The web URL of a GitLab note under an API URL with a path prefix.** `issuex`
  keeps the prefix (`https://example.com/gitlab/api/v4` gives notes under
  `https://example.com/gitlab/…`), which is GitLab's page; the hub's own code
  drops it. Parley records the difference.
- **GitLab's `work_in_progress` flag.** `issuex` keeps counting it as a draft;
  GitLab sets it together with `draft`.
- **New operations, new forges, webhook deliveries, request rules and failure
  kinds.** They are PRD 03's and do not change.
- **The text limits and the GitLab assignees rule.** Parley spec 68 moves them;
  they do not change here.

## Background

`issuex` v0.10.0 (`d93d61f`, PRD 03, specs 02 to 05, all tasks done) is built
from explicit configuration, pages every list, reports six failure kinds and
registers every forge with its rules. Parley's spec 66
(`parley/.specs/66_forge_client_through_issuex`) routes every forge request of
the hub through it. Its Design Decision 6 says the hub's response bodies are
its contract and that a value the hub answers today which `issuex` does not
expose blocks the task that needs it. The run stopped in task 1 on the
repository read. The values below are what the hub answers today
(`parley/internal/forge/github.go`, `gitlab.go`, `label_write.go`, response
types in `types.go`) against what `issuex` returns (`issuex/types.go`, the
adapters in `issuex/github*.go` and `issuex/gitlab*.go`).

What `issuex` does today:

- **Merge settings** (`Repository.AllowMergeCommit`, `AllowSquashMerge`,
  `AllowRebaseMerge`) are `bool`. GitHub gives them only to a credential that
  may administer the repository, so for any other credential `issuex` reports
  `false` where the forge said nothing; the hub answers `null`. On GitLab
  (`GetRepository`, `issuex/gitlab.go`) an absent `merge_method` is reported as
  a merge commit allowed, and an absent `squash_option` as squash allowed.
- **Permissions.** GitHub leaves `permissions` out of an anonymous answer;
  `issuex` decodes all three as `false`, so a public repository read anonymously
  reports `pull: false`. The hub answers `pull: true`: the read succeeded.
- **Visibility.** GitLab's `Private` is true for `private` and `internal`
  only; the hub reports private for every visibility but `public`, an absent
  one included.
- **Comments.** `ListComments` of the GitLab adapter (`issuex/gitlab_issues.go`)
  builds each comment without `ID` and `UpdatedAt`; the note's `id` and
  `updated_at` are in GitLab's answer and are not decoded.
- **States.** The GitHub adapter passes a pull request's `state` through as
  GitHub gives it (`open` or `closed`, a merged one `closed`) and `Merged` only
  from GitHub's `merged` member; the GitLab adapter gives `merged` as a state
  and passes `locked` through. The hub reports `open`, `closed` or `merged`,
  and `merged` also when only `merged_at` is set. A GitLab issue's `locked`
  state is passed through as well; the hub reports it as `open`.
- **Changed files.** `normalizeFileStatus` (`issuex/github_pr.go`) maps GitHub's
  `renamed` and `copied` to `modified`; the GitLab adapter does not decode
  `renamed_file`. The hub reports `renamed`, and `added` for a copy. The GitLab
  adapter counts lines by skipping every line that starts with `+++` or `---`;
  GitLab's `diff` text holds no file headers, so an added line whose content
  starts with `++` is not counted. The hub counts it.
- **Check runs.** The GitHub adapter passes GitHub's `status` and `conclusion`
  through (`waiting`, `requested`, `timed_out`, `action_required`, `stale` and
  others); the GitLab adapter translates job statuses, but reports `pending`,
  `created` and every status it does not know as `in_progress`, and ignores
  `allow_failure`. The hub reports `queued` for a job that has not started and
  `neutral` for a failed job that is allowed to fail. `Summary` is GitHub's
  `output.title` when the summary is empty, and on GitLab a text `issuex`
  writes itself (`"<stage>: <status> (<failure reason>)"`); the hub reports the
  forge's summary, `""` when the forge gives none. A pull request without a
  head commit sends a request to `/commits//check-runs`; the hub answers no
  check runs.
- **Reviews.** The GitHub adapter keeps `pending` reviews, which their authors
  have not submitted; the hub leaves them out. The GitLab adapter ends the
  approvals on a page of their own and names a next page in the notes phase
  even when the merge request has no note, so a caller reads one extra empty
  page; the hub fills the page on which the approvals end with notes, and names
  no next page when nothing follows.
- **GitLab pages.** `gitlabHasNextPage` reads only `X-Next-Page`; GitLab's
  keyset pagination, and Parley's fake forge (`parley/internal/forge/forgetest`),
  name the next page only in `Link`.
- **Label writes.** GitHub's `RemoveLabel` treats every 404 as success, so
  removing a label from an issue that does not exist succeeds; the hub answers
  `404 forge_not_found` then. `EnsureLabel` posts a create first and reads the
  label when the forge says it exists; the hub reads first, so an existing label
  is answered without a write, also for a credential that may not create labels.
  A label read from GitLab keeps GitLab's leading `#` in its colour; the hub
  answers six lower-case hex digits without it.
- **Positions.** A check-run position carries the head commit (GitHub) or the
  pipeline id (GitLab) the first page found, unchecked; the hub refuses a
  cursor whose anchor is not a full commit id or a positive decimal pipeline
  id.

`cmd/issue` writes `issuex`'s types into its JSON output
(`cmd/issue/testdata/schema.golden.json`) and counts checks by conclusion or
status (`checkCounts`, `cmd/issue/call.go`), so its output follows every change
here. The exported API is recorded in `api_test.go`. The checks are
`go test ./... -count=1` and `golangci-lint run ./...`; `make check` runs
`fmt`, `vet`, `lint` and `test-short`.

## Requirements

### Repository

`GetRepository` reports each of the three merge settings as allowed, not
allowed, or not reported (Design Decision 1):

- GitHub: each setting as `allow_merge_commit`, `allow_squash_merge` and
  `allow_rebase_merge` give it; not reported when the member is absent.
- GitLab: `merge_method` `merge` allows a merge commit and not a rebase;
  `rebase_merge` and `ff` allow a rebase and not a merge commit; any other
  value allows neither; an absent `merge_method` reports both as not reported.
  `squash_option` `never` does not allow squash, any other value allows it, and
  an absent one reports squash as not reported.

Permissions: on GitHub, an answer without `permissions` reports pull allowed
and push and admin not allowed, because the forge answered the read. On GitLab
the permissions stay derived from the access level as today (pull at level 20
or a project that is not private, push at 30, admin at 40). A GitLab project is
private unless its `visibility` is `public`.

`MergePullRequest` with the default method treats a merge setting that is not
reported as not allowed, as it treats `false` today, so its choice of method
does not change.

### Issue and pull request states

An issue's `State` is `open` or `closed`: GitLab's `opened` and `locked` are
`open`. A pull request's `State` is `open`, `closed` or `merged`, and `Merged`
is true exactly when `State` is `merged`. A pull request is merged when the
forge says so by its state or its `merged` member, or when it gives a
`merged_at` time; GitLab's `locked` is `open`. `GetPRState` reports the same
state and merged flag as `ReadPullRequest` for the same pull request, on both
forges. `CreatePullRequest` keeps reporting `Merged` false.

### Comments

A comment read from GitLab, by `ListComments` or as part of `ReadIssue`, carries
the note's `id` as `ID` and its `updated_at` as `UpdatedAt`, as a GitHub comment
does; a note without `updated_at` has the zero time. The notes GitLab writes
itself stay left out. `HTMLURL` stays the comment's web page on both forges.

### Changed files

`ListChangedFiles` reports `Status` as one of `added`, `modified`, `deleted`
and `renamed`:

- GitHub: `added` and `copied` are `added`; `removed` is `deleted`; `renamed`
  is `renamed`; every other status is `modified`.
- GitLab: `new_file` is `added`, `deleted_file` is `deleted`, `renamed_file` is
  `renamed`, checked in that order; otherwise `modified`.

On GitLab, `Additions` and `Deletions` count every line of the `diff` text that
starts with `+` or `-`, except the file header lines `+++` and `---` that come
before the first hunk header (`@@`). A diff that holds no header counts every
such line; an empty or absent diff counts zero. A deleted file is named by its
old path, every other file by its new path, as today.

### Check runs

`ListCheckRuns` reports `Status` as `queued`, `in_progress` or `completed`, and
`Conclusion` as `success`, `failure`, `cancelled`, `skipped`, `neutral`, or `""`:

- GitHub: `in_progress` and `completed` are themselves; every other status is
  `queued`. A completed run's conclusion `success`, `failure`, `neutral`,
  `cancelled` and `skipped` are themselves; `timed_out`, `action_required` and
  `startup_failure` are `failure`; `stale` is `cancelled`; any other conclusion,
  or none, is `""`. A run that is not completed has conclusion `""`.
- GitLab, a job of the merge request's latest pipeline: `running` is
  `in_progress`; `success`, `failed`, `canceled` and `skipped` are `completed`
  with conclusion `success`, `failure`, `cancelled` and `skipped`, except a
  `failed` job with `allow_failure` true, whose conclusion is `neutral`; every
  other status (`created`, `pending`, `preparing`, `waiting_for_resource`,
  `manual`, `scheduled` and any status GitLab adds) is `queued` with conclusion
  `""`.

`Summary` is the forge's own summary of the run: GitHub's `output.summary`,
`""` when it is absent or null; `""` on GitLab, which gives a job none.

A GitHub pull request whose head commit the forge does not give has no check
runs: `ListCheckRuns` answers an empty list with no next position, after the
pull request read and without a further request. A position whose head is not
a full commit id (40 or 64 lower-case hex digits) on GitHub, or whose pipeline
is not a positive decimal integer without sign or leading zero on GitLab, is
refused with `ErrInvalidRequest` before any request is sent, as every position
the operation cannot read is today.

### Reviews

`ListReviews` reports `State` as `approved`, `changes_requested`, `commented`
or `dismissed`. On GitHub, a review in state `pending` is left out once the
page is read, so a page may hold fewer reviews than its size; the next
position is named as the forge names it.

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

### GitLab pages

Every paged read of the GitLab adapter (issues, comments, changed files, check
runs, review notes) names a next position when GitLab's answer names a next
page by a `Link` header with `rel="next"` or by a non-empty `X-Next-Page`
header, and when the page held at least one entry; otherwise none. The GitHub
adapter keeps reading `Link` only.

### Label writes

`RemoveLabel` on GitHub succeeds when the issue exists and does not carry the
label, and fails with the forge's not-found failure (`*Error` of `KindStatus`,
status 404, `IsNotFound` true) when the issue does not exist. A failure of the
read that tells the two apart is that read's failure. On GitLab removing a
label stays one update.

`EnsureLabel` reads the label first. A label that exists is returned with
"existed" true and no create request is sent. A label that does not exist (the
read fails with 404) is created and returned with "existed" false. When the
create fails because the label exists (a concurrent create: GitHub's 422
`already_exists`, GitLab's 409 or 400 "already exists"), the label is read
again and returned with "existed" true; if that read finds no label, the
create's failure is returned. Every other failure of a read or the create is
returned as it is. A label's `Color` is six lower-case hex digits without `#`
on both forges, and `Description` is `""` when the forge gives none.

### Command line and API record

`cmd/issue` keeps every form and flag. Its JSON output follows the values
above: `allow_merge_commit`, `allow_squash_merge` and `allow_rebase_merge`
appear when the forge reports them, `false` included, and are absent when it
does not; a GitLab comment carries `id` and `updated_at`; statuses,
conclusions and states take the values above. Its output schema
(`cmd/issue/testdata/schema.golden.json`) and the exported-API record
(`api_test.go`) are regenerated deliberately by this change, and nothing else
in either changes.

### Flows

- **Repository read for a server.** A consumer builds a client with
  `issuex.New` for a GitHub repository with a token that may not administer it,
  and calls `GetRepository`; the test forge answers without the `allow_*`
  members; the consumer receives the three merge settings as not reported and
  its own permissions as the forge gave them. The same call for a GitLab
  project whose answer holds no `merge_method` and no `squash_option` reports
  all three as not reported.
- **Anonymous read.** A client built with no token reads a public GitHub
  repository; the forge's answer has no `permissions`; `GetRepository`
  reports pull allowed, push and admin not allowed.
- **Pull request detail on GitLab.** A client reads a merge request whose
  latest pipeline has a running job, a pending job and a failed job allowed to
  fail, a renamed file and one approval and three notes, at page size 2,
  through `ListCheckRuns`, `ListChangedFiles` and `ListReviews` against the
  test forge, which names next pages only by `Link`; the consumer reads
  `in_progress`, `queued` and `completed`/`neutral`, the file as `renamed`, the
  reviews as [approval, note 1], [note 2], [note 3] with no position after the
  last page.
- **Command line.** An operator runs `issue <the GitLab project's URL>` (the
  repository form) against the test forge with a project that reports no
  squash option; the JSON output has no `allow_squash_merge` member.

## Design Decisions

1. A merge setting the forge does not report is absent, not `false`: a
   consumer cannot tell "not allowed" from "not said" otherwise, and the
   repository's settings are what a merge chooses its method from. The fields
   become `*bool`; v0 allows the break, and `cmd/issue`'s output stays valid
   JSON of the same schema type.
2. GitLab's `permissions.pull` stays derived from the access level (the user's
   decision): a Guest on a private project cannot clone it, so `pull: false` is
   what GitLab allows. Parley records the difference in an erratum to its spec
   66 instead of `issuex` reporting `true`.
3. A GitHub answer without `permissions` reports pull allowed: the forge
   answered the read, so the repository is readable by the credential.
4. One vocabulary for states, statuses and conclusions, and it is Parley's
   (PRD §12 and its response types): the only consumer with a fixed contract
   for them, already specified and tested. `cmd/issue`'s check counts change
   with it (a pending GitLab job counts as `queued`, not `in_progress`).
5. `Summary` holds only the forge's own summary: a text `issuex` composes
   (GitHub's title, GitLab's stage and status) is not the forge's summary, and
   a consumer that wants a stage or a title asks for it as its own value later.
6. A time the forge does not give stays the zero `time.Time` instead of a
   pointer: the zero time is never a forge's real time, and a consumer maps it
   to its own absent value. No time field changes type.
7. GitLab's review pages take the hub's shape, because a consumer's page
   (`limit`, `next_cursor`) is one `issuex` page and a page that names a next
   page holding nothing is an extra request for every caller.
8. Ensure label reads before it creates, so a credential that may read labels
   but not create them is answered for an existing label, and an existing
   label costs one request instead of a refused create and a read.
9. The release is v0.11.0; it breaks the exported API (merge settings), and
   `spec` and `agent-fox` migrate when they upgrade, as for v0.10.0.

## Dependencies

- `.specs/03_issuex_paged_reads_and_writes` (all 5 tasks done): its paged reads
  and positions are the ones whose values and page shapes change; its intent
  does not.
- `.specs/04_issuex_forge_registry` (all 4 tasks done): the adapters it
  registers are the ones changed.
- `.specs/02_issuex_explicit_client` and `.specs/05_issuex_webhook_deliveries`
  (all tasks done): unchanged.
- PRD 03 (`docs/prd/03-make-issuex-embeddable-in-a-server.md`), released as
  v0.10.0: this PRD closes what it left for Parley's read and write routes.
- Parley spec 66 (`parley/.specs/66_forge_client_through_issuex`, active, task 1
  of 5 blocked): the consumer whose contract the values here are taken from;
  it requires the release of this package once it is tagged.
- Parley PRD §12 (`parley/docs/prd/12_forge.md`) and the hub's response types
  (`parley/internal/forge/types.go`): the source of the vocabularies adopted.

## Verified External API

Standard library only; no new symbol is used.

## Glossary

- **forge-neutral value**: a value `issuex` returns from one fixed set that is
  the same for every forge, whatever word the forge used.
- **not reported**: a value the forge's answer does not give; `issuex` returns
  it as absent (a nil pointer), never as a default.
- **position**: the opaque value a paged read returns to continue at the next
  page; it carries the head commit or pipeline a check-run listing started
  from, and the phase of a GitLab review listing.
- **approval phase**: the pages of a GitLab review listing that hold
  approvals, before the notes.
