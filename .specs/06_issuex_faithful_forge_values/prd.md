---
spec_id: "06"
spec_name: "issuex_faithful_forge_values"
title: "Report repository, state, comment, file and check values faithfully and forge-neutrally"
status: "active"
created_at: "2026-12-01T08:00:04Z"
intent_hash: "b9cfd3951528a9b634deb34afa2db9339cdaf03900da9f9f487a0814a9e1ab96"
contract_hash:
  requirements.json: "78897fa9cc3c11dd2671feef6d0a7bba4f136f6f1121845c8e88e88ee5496c0d"
  tasks.json: "02e1a367666429666fc37c178da35aab4a1339c5f96b9151ff787daa826ec374"
schema_version: 3
source: "docs/prd/04-report-forge-values-faithfully-and-forge-neutrally.md"
---

# Report repository, state, comment, file and check values faithfully and forge-neutrally

## Intent

A consumer of `issuex` should be able to answer what a forge says without
knowing which forge said it. Today `issuex` fills in repository values the
forge did not give (merge settings, permissions), drops values the forge gives
(a GitLab comment's id, a renamed file), and passes states, file statuses and
check-run statuses on in one forge's own vocabulary while it translates them
for the other. This package makes every value of a repository read, an issue
or pull request read, a comment, a changed file and a check run either what
the forge said, in one vocabulary for every forge, or explicitly absent, so
that a consumer maps those values to its own types and never decodes a
forge's answer itself.

## Goals

1. A repository read reports each merge setting (merge commit, squash, rebase)
   as allowed, not allowed or not reported, and reports "not reported" when
   and only when the forge's answer does not give it, on GitHub and on GitLab.
2. A repository read reports pull allowed when GitHub's answer has no
   `permissions`, and a GitLab project as private unless it is public.
3. A GitLab comment carries the note's id and its last update time, as a
   GitHub comment does.
4. Issue states, pull-request states, changed-file statuses, and check-run
   statuses and conclusions each come from one fixed set of values, the same
   set for GitHub and GitLab, listed in this PRD; no value outside its set is
   ever returned.
5. A renamed file is reported as `renamed` and a copied file as `added`, on
   both forges.
6. A check run's summary is the forge's own summary, and a check-run listing
   never sends a request for a head commit the forge did not give.
7. Parley spec 66 (`forge_client_through_issuex`) can map every repository,
   state, comment, changed-file and check-run value its routes answer from
   `issuex`'s values, except GitLab's `permissions.pull` (Design Decision 2).

## Non-goals

- **Package 07 (`issuex_review_pages_and_label_writes`)**, the second half of
  PRD 04, written after this one: GitLab pages named by a `Link` header,
  review states and the shape of GitLab's review pages, `RemoveLabel` and
  `EnsureLabel`, and a label's colour.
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
(`parley/internal/forge/github.go`, `gitlab.go`, response types in
`types.go`) against what `issuex` returns (`issuex/types.go`, the adapters in
`issuex/github*.go` and `issuex/gitlab*.go`).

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
- **Positions.** A check-run position carries the head commit (GitHub) or the
  pipeline id (GitLab) the first page found, unchecked; the hub refuses a
  cursor whose anchor is not a full commit id or a positive decimal pipeline
  id.

`cmd/issue` writes `issuex`'s types into its JSON output
(`cmd/issue/testdata/schema.golden.json`) and counts checks by conclusion or
status (`checkCounts`, `cmd/issue/call.go`), so its output follows every change
here. The exported API is recorded in `testdata/api/issuex.golden`, checked by
`TestExportedAPI` in `api_test.go`. The checks are `go test ./... -count=1` and
`golangci-lint run ./...`; `make check` runs `fmt`, `vet`, `lint` and
`test-short`.

## Requirements

### Repository merge settings

`GetRepository` reports each of the three merge settings as allowed, not
allowed, or not reported (Design Decision 1):

- GitHub: each setting as `allow_merge_commit`, `allow_squash_merge` and
  `allow_rebase_merge` give it; not reported when the member is absent.
- GitLab: `merge_method` `merge` allows a merge commit and not a rebase;
  `rebase_merge` and `ff` allow a rebase and not a merge commit; any other
  value allows neither; an absent `merge_method` reports both as not reported.
  `squash_option` `never` does not allow squash, any other value allows it, and
  an absent one reports squash as not reported.

`MergePullRequest` with the default method treats a merge setting that is not
reported as not allowed, as it treats `false` today, so its choice of method
does not change.

`cmd/issue` keeps every form and flag. In its JSON output
`allow_merge_commit`, `allow_squash_merge` and `allow_rebase_merge` appear
when the forge reports them, `false` included, and are absent when it does
not. The exported-API record (`testdata/api/issuex.golden`) is regenerated
deliberately, and nothing but the three fields' type changes in it.

### Repository permissions and visibility

On GitHub, an answer without `permissions` reports pull allowed and push and
admin not allowed, because the forge answered the read; an answer with
`permissions` reports them as given. On GitLab the permissions stay derived
from the access level as today (pull at level 20 or a project that is not
private, push at 30, admin at 40). A GitLab project is private unless its
`visibility` is `public`, an absent visibility included.

### Issue and pull request states

An issue's `State` is `open` or `closed`. A pull request's `State` is `open`,
`closed` or `merged`, and `Merged` is true exactly when `State` is `merged`. A
pull request is merged when the forge says so by its state or its `merged`
member, or when it gives a `merged_at` time; GitLab's `locked` is `open`.
`GetPRState` reports the same state and merged flag as `ReadPullRequest` for
the same pull request, on both forges. `CreatePullRequest` keeps reporting
`Merged` false.

### Comments

A comment read from GitLab, by `ListComments` or as part of `ReadIssue`, carries
the note's `id` as `ID` and its `updated_at` as `UpdatedAt`, as a GitHub comment
does; a note without `updated_at` has the zero time. The notes GitLab writes
itself stay left out. `HTMLURL` stays the comment's web page on both forges.
`cmd/issue`'s output of a GitLab comment carries `id` and `updated_at`.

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

`cmd/issue`'s summary counts checks by these values (a pending GitLab job
counts as `queued`).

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
  fail, and a renamed file, through `ListCheckRuns` and `ListChangedFiles`
  against the test forge; the consumer reads `in_progress`, `queued` and
  `completed`/`neutral`, and the file as `renamed`.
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
7. The release is v0.11.0, after package 07; it breaks the exported API (merge
   settings), and `spec` and `agent-fox` migrate when they upgrade, as for
   v0.10.0.
8. PRD 04 is written as two packages, this one and 07, because its nine areas
   are more than one package holds; this one comes first because it carries
   the exported-API break and the vocabularies 07's review states join.
9. An issue's state is `closed` when the forge says `closed`, or `merged` (a
   merge request read through `ReadIssue`, which GitHub's issue read reports
   as `closed` for a merged pull request); every other value, `opened`,
   `locked` and any value a forge adds, is `open`. A pull request that is
   neither merged nor `closed` is `open`, whatever other state the forge
   names: so no state outside the set is ever returned.
10. The full-commit-id and pipeline-id check applies to a position a caller
    passes back. The first page uses the head commit the forge gives as it
    is, an empty one meaning no check runs, and GitLab's pipeline id, which
    the forge gives as a number.
11. `cmd/issue --schema` does not change: its schema describes a pointer as
    its pointee and the three members were already optional, so
    `cmd/issue/testdata/schema.golden.json` regenerated is the same file. Only
    `testdata/api/issuex.golden` changes, in the three fields' type.

## Dependencies

- `.specs/03_issuex_paged_reads_and_writes` (all 5 tasks done): its paged reads
  and positions are the ones whose values change; its intent does not.
- `.specs/04_issuex_forge_registry` (all 4 tasks done): the adapters it
  registers are the ones changed.
- `.specs/02_issuex_explicit_client` and `.specs/05_issuex_webhook_deliveries`
  (all tasks done): unchanged.
- PRD 03 (`docs/prd/03-make-issuex-embeddable-in-a-server.md`), released as
  v0.10.0: this PRD closes what it left for Parley's read routes.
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
  from.
