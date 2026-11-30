# Make issuex embeddable in a server

## Intent

`issuex` is the one forge client of the agent-fox programs, and every forge it
supports should be available to every program that uses it. Today it is shaped
for a command line: building a client reads its token and API address from the
process environment, lists are read whole, failures are one error type, and it
knows nothing of webhooks. A server that serves many repositories with a
credential each, such as Parley, cannot use it, and so carries its own GitHub
and GitLab code that a forge added to aflib never reaches. This package makes
`issuex` a client built only from what its caller names, under a server's
request rules, and puts every rule that differs between forges, detection,
limits, capabilities and webhook deliveries included, in the forge's adapter,
so that a forge registered with `issuex` works in every consumer without a
change to that consumer.

## Goals

1. Building a client and using it reads no environment variable and starts no
   subprocess: with `GITHUB_TOKEN`, `GH_TOKEN`, `GITLAB_TOKEN`,
   `GITHUB_API_URL` and `GITLAB_API_URL` all set, a client configured with no
   credential sends no `Authorization` header and calls the configured API URL.
2. Issues, an issue's comments, a pull request's changed files, check runs and
   reviews are read one page at a time, with a page size from 1 to 100 and an
   opaque position that continues at the next page.
3. A failed request reports exactly one of six failure kinds, with the forge's
   status, headers and body (cut at the body limit) where the forge answered;
   no failure message carries the credential.
4. An issue update can clear the body, remove every label and remove every
   assignee.
5. A forge registered by a package outside `issuex` is detected, given its
   default API URL, used for every operation it supports, and recognises,
   verifies and reduces its own webhook deliveries, with no file of `issuex`
   naming it, shown by a test forge registered from a test package.
6. `cmd/issue` keeps every form, flag and environment variable it documents
   today, on the new API, in the same release.

## Non-goals

- **A third forge.** Forgejo, Gitea and Bitbucket adapters are later PRDs
  here; this one makes them possible without consumer changes.
- **Migrating `spec` and `agent-fox`.** They move to this release when they
  upgrade aflib, in their own repositories. Parley's move is Parley's PRD 24.
- **Registering webhooks on a forge.** `issuex` verifies and reads deliveries;
  creating, changing or deleting a forge's webhook is not its job.
- **Storing or deduplicating deliveries, or naming a consumer's events.** That
  is the consumer's: Parley's delivery log and its `parley.forge.*` names stay
  in Parley.
- **Resolving GitLab assignees by user id.** The forge reports that it does
  not take assignees by name; a lookup is a later change.
- **New operations.** No milestones, projects, releases, locking or review
  submission; the operations of today's `Client` are the set.
- **`jobqueue`.** It does not change.

## Background

`issuex` (`issuex/`, about 3,400 lines plus tests, standard library only) was
imported from agent-fox by spec 01
(`docs/prd/01-import-issuex-and-jobqueue.md`); `cmd/issue`
(`docs/prd/02-ship-an-issue-command.md`, ADR 01) is a shell around it, and
`envelope` describes its output. Its consumers outside this module are `spec`
(v0.9.0, 14 files), `agent-fox` (a pseudo-version of 2026-10-19:
`internal/fix`, `internal/triage`, `internal/worker`, `internal/service/*`,
`internal/toolio` and others) and the legacy `hub` (by `replace`). aflib is
v0.9.0.

What stands between it and a server today:

- **Environment.** `detectForge`, `classifyHost`, `hostEndpoint`
  (`issuex/detect.go`), `NewGitHub` (`issuex/github.go`), `NewGitLab`
  (`issuex/gitlab.go`) and `ParseRemote` (`issuex/parse.go`) read the five
  variables above; an empty `Options.Token` falls back to the environment's
  token, so a caller meaning "no credential" sends its process's token.
  `DetectRepo` runs `git remote get-url`. `docs/configuration.md` documents
  the precedence.
- **Lists.** `ListIssues` takes a `Limit` (default 100); `ListComments` reads
  up to 5 pages of 100; `ReadChangedFiles`, `GetCIChecks` and `GetPRReviews`
  read every page; nothing returns a position.
- **Failures.** `HTTPError` (method, path, status, message, rate-limit
  headers) and the sentinels of `issuex/errors.go`; a timeout, a refused
  redirect and an unreachable host are not told apart, and the forge's body is
  dropped.
- **Requests.** `forgeHTTP.do` (`issuex/transport.go`) reads up to 8 MiB and
  retries a rate limit once when the wait is at most 120 seconds, through a
  `func(time.Duration)` that a context cannot end; the default `http.Client`
  has a 30-second timeout; each adapter sets its own redirect policy; the user
  agent defaults to `agent-fox`.
- **Updates.** `UpdateIssueRequest` has `omitempty` strings and slices, so an
  update cannot clear a body or every label (ADR 01 names the limit); the
  GitLab adapter never sends assignees.
- **Paths.** GitHub paths take owner and name unescaped
  (`fmt.Sprintf("/repos/%s/%s/…")`); a label goes through `url.PathEscape`,
  which leaves `.` and `..` as path segments.
- **Forges.** `RegisterAdapter(ForgeType, factory)` exists and
  `NewWithOptions` looks every forge up in it, but `forgeNamedIn`,
  `classifyHost`, `hostEndpoint` and `IssueRef.URL` know only `github` and
  `gitlab`, so a third adapter is never detected.
- **Limits.** `GitHubMaxBodyLength` 65,536 and `GitLabMaxBodyLength` 1,048,576
  (`issuex/bodylimit.go`); GitLab documents 1,000,000.
- **Webhooks.** None. Parley verifies and reduces GitHub and GitLab deliveries
  itself (`parley/internal/forge/ingress.go`, `github_hook.go`,
  `gitlab_hook.go`, `reduce.go`; Parley PRD §12, FRG-FR-036 to FRG-FR-040).

The checks are `go test ./... -count=1` and `golangci-lint run ./...` (spec
01's `test_commands`); the exported-API golden (`api_test.go`) is regenerated
deliberately by this change.

## Requirements

### Explicit configuration

A client is built from a configuration its caller names: the forge (a
registered forge name), the API URL, the credential (a token, or none), the
user agent, the HTTP transport, the clock, the wait, the deadline of one
request and the body limit. Building and using it reads no environment
variable and runs no subprocess. A setting left empty takes its default: the
forge's default API URL for the repository's host, no credential, user agent
`agent-fox`, a deadline of 30 seconds, a body limit of 8 MiB. With no
credential a request carries no `Authorization` header.

When the forge is not named, it is detected from the API URL and the remote
URL by the registry (see Forge registry).

A separate step builds a configuration from the environment: it reads
`GITHUB_API_URL`, `GITHUB_TOKEN`, `GH_TOKEN`, `GITLAB_API_URL`,
`GITLAB_TOKEN` and the working tree's origin remote with today's precedence
and its rule that a token goes only to the host it is configured for
(`docs/configuration.md`), and returns the configuration; it is the only part
of `issuex` that reads the environment or runs `git`. `cmd/issue` uses it, so
its documented variables keep their meaning.

Failures, each before anything is sent:

- A forge name that is not registered: `ErrUnsupportedForge`, naming it.
- An API URL that is not an absolute `https` or `http` URL with a host, or
  that has userinfo, a query or a fragment: a configuration error naming the
  URL with any userinfo removed.
- No forge named, and the API URL and the remote name no registered forge or
  more than one: `ErrAmbiguousForge`, naming the host.

### Request rules

Every request a client sends:

- carries the configured user agent and the forge's own headers, and the
  credential only to the configured API URL's host;
- goes through the caller's transport, whose proxy setting is kept;
- follows a redirect only to the same scheme, host and port, at most 10
  times; the target of a refused redirect is never requested;
- is answered completely, body included, within the deadline, or fails;
- has its body read up to the body limit;
- when rate limited, is retried once if the forge states a wait that fits in
  what is left of the deadline; the wait ends when the context is cancelled,
  and the cancellation is the result.

### Typed failures

A failed request is exactly one of:

| Kind | When | Carries |
|---|---|---|
| redirect | a redirect to another scheme, host or port, or more than 10 | the cause |
| timeout | no complete answer within the deadline, connecting included | the cause |
| rate limited | rate limited with no stated wait, a wait that does not fit, or again on the retry | status, headers, body, the stated wait when there was one |
| status | any other answer of 400 or more | status, headers, body cut at the limit |
| unreadable | a body that cannot be read, or a body over the limit on an answer below 400 | status, headers, the cause |
| unreachable | DNS, TCP or TLS failure | the cause |

A 403 is rate limited when it reports no remaining requests or names a
secondary rate limit, and status otherwise. `IsNotFound`, `IsConflict` and
`IsRateLimited` answer for these kinds as they do today for the same answers.
No message carries the credential.

### Paged reads

List issues, list an issue's comments (oldest first), list a pull request's
changed files, list a pull request's check runs and list a pull request's
reviews (oldest first) each take a page size from 1 to 100 and an optional
position, and return the page and the next position, or none on the last
page.

- A position is opaque and valid only for the same operation, repository,
  number and filter; any other use, and a size outside 1 to 100, fail before
  anything is sent.
- The check runs are those of the head revision the first page read; later
  pages read that revision even when the head has moved.
- The issue list never holds pull requests and takes `state` (`open`,
  `closed`, `all`; default `open`), `sort` (`created`, `updated`; default
  `created`), `direction` (`asc`, `desc`; default `desc`), `labels` (an issue
  carries all of them) and `assignee` (a login).
- Each has a read-all form that follows positions until the last page or a
  maximum number of items the caller gives, and says whether it stopped at
  the maximum. A failure on a later page returns the items read so far with
  the failure.

The whole-list methods of today's `Client` are replaced by these.

### Writes

- **Update issue.** Title, body, state, labels and assignees are each left
  alone or set: an empty body clears it, an empty label list removes every
  label, an empty assignee list removes every assignee; an update that sets
  nothing fails before anything is sent. On a forge that does not take
  assignees by name they are not sent, and an update that sets only assignees
  fails before anything is sent.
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

### Forge registry

A forge is registered once, under a lower-case name, by its adapter package.
Its registration gives `issuex` the name, how to tell from a host name or an
API URL that a host is this forge, the default API URL for a host, the body
limit, whether assignees are given by name, the operations it supports, and
its webhook scheme. The registry lists the forges in registration order,
GitHub then GitLab first.

- Detection: an API URL that names exactly one registered forge decides; else
  a remote host that names exactly one decides; else `ErrAmbiguousForge`. A
  value naming two forges is ambiguous, never decided by order.
- Registering a name twice panics at registration, naming the forge.
- An operation the forge does not support fails with `ErrUnsupportedForge`,
  naming the forge and the operation, and sends nothing.
- `IssueRef.URL` and `ParseIssueURL` work for every registered forge.
- GitHub and GitLab are registered this way and answer as they do today,
  except where this PRD changes it.

### Webhook deliveries

A forge's adapter, given a delivery's headers, says whether the delivery is in
its scheme, and whether its scheme authenticates by headers alone (so a server
can refuse before reading the body). Given the headers, the body and the
secret, it verifies the delivery, comparing in constant time:

- GitHub: `X-Hub-Signature-256` appears exactly once and equals `sha256=`
  followed by the lower-case hex HMAC-SHA256 of the raw body under the secret.
- GitLab: `X-Gitlab-Token` appears exactly once and equals the secret.

A verified delivery gives its id (GitHub `X-GitHub-Delivery`; GitLab
`Idempotency-Key`, else `X-Gitlab-Event-UUID`) and its event name
(`X-GitHub-Event`, `X-Gitlab-Event`). A missing id, an id that is not 1 to 255
printable ASCII characters, or a missing event name is a failure saying which.

Reducing the body gives the repository path (GitHub `repository.full_name`,
GitLab `project.path_with_namespace`) or none, the sender's login, and a
possibly empty list of forge-neutral events:

- `issue` `opened`, `edited`, `closed`, `reopened`, `labeled`, `unlabeled`:
  number, web URL, title, label names, and the label of a label action;
- `comment` `created`: the number, the comment's web URL, whether it is on a
  pull request;
- `pull_request` `opened`, `reopened`, `synchronize`, `closed`, `merged`:
  number, web URL, head and base branch;
- `push`: the ref and the revisions before and after.

The GitHub and GitLab mappings are Parley PRD §12's FRG-FR-040 table
unchanged, GitLab's issue `update` included (`edited` when the title or
description changed, then one `unlabeled` per removed and one `labeled` per
added label, each group in name order). A body that is not one JSON object, or
lacks a field the mapping requires or has it with the wrong type, is malformed
and names the field; an event or action without a mapping reduces to no
events, which is not an error.

### Flows

- **A server reads a page.** With `GITHUB_TOKEN` set, a server builds a GitHub
  client with no credential, lists issues with size 2, gets two issues and a
  position, lists again with the position and gets the rest and no position;
  the test forge saw no `Authorization` header.
- **A server verifies a delivery.** A server finds the GitHub adapter
  recognises a delivery's headers, verifies it against the secret, reads its
  id and event name, and reduces an `issues` `labeled` body to one `issue`
  `labeled` event with the repository path and sender.
- **A third forge appears.** A test package registers `testforge`; detection
  from an API URL naming it chooses it; every operation reaches its test
  server; its deliveries are recognised, verified and reduced; no file of
  `issuex` names it.
- **The command keeps working.** `issue` run with `GITHUB_TOKEN` set reads an
  issue, updates it with an empty body, and lists comments page by page
  through the read-all form, with the envelope it writes today.

## Design Decisions

1. The API breaks in v0.10.0 rather than growing beside the old one: one
   client shape is cheaper to keep than two, and v0 allows it. `spec` and
   `agent-fox` migrate when they upgrade (the user's decision).
2. Reading the environment is a separate step that returns a configuration,
   not part of building a client, so a server never reaches it by leaving a
   field empty and a command line keeps its variables.
3. Lists are paged only, with a read-all form bounded by the caller, which
   replaces `IssueList.Incomplete` and `CommentList.Truncated`.
4. Webhook verification and reduction live in the forge's adapter (the user's
   decision), so a forge added here is complete for every consumer.
5. The neutral event vocabulary is Parley's FRG-FR-040 set: the only consumer
   relaying deliveries, with a mapping already specified and tested.
6. Size cuts on event fields (title 256 bytes, label 1,024 bytes, 100 label
   events) stay with the consumer: they are its event-size policy, not the
   forge's.
7. An API URL may be `https` or `http` (the user's decision); a consumer with
   a stricter policy, as Parley's settings, applies it itself.
8. The GitLab body limit is 1,000,000, GitLab's documented limit (the user's
   decision).
9. A rate-limit wait is bounded by the request's deadline instead of 120
   seconds, so a request never outlives its deadline.
10. The work is larger than one package (seven areas); `spec` splits it, with
    explicit configuration, request rules and typed failures first.

## Dependencies

- `.specs/01_import_issuex_and_jobqueue` (active, 10 of 10 tasks done): the
  `issuex` it imported changes; its intent does not.
- ADR 01 (`docs/adr/01-ship-a-command-for-the-forge-client.md`): the limits
  it names (no clearing update) are lifted; the command reads the environment
  through the new step.
- Parley PRD §12 (`parley/docs/prd/12_forge.md`), FRG-FR-008, FRG-FR-009,
  FRG-FR-029 and FRG-FR-036 to FRG-FR-040: the source of the request rules,
  failure kinds and webhook mappings adopted here.
- Parley PRD 24 (`parley/docs/prd/24_forge_client_from_aflib.md`): the first
  consumer of this release.

## Verified External API

Standard library only. Read in the Go 1.27 standard library:
`net/http.Client.CheckRedirect`, `net/http.RoundTripper`, `crypto/hmac.New`,
`crypto/hmac.Equal`, `crypto/subtle.ConstantTimeCompare`, `net/url.PathEscape`.

## Glossary

- **adapter**: the code of one forge behind the forge-neutral client,
  registered under the forge's name.
- **explicit configuration**: what a client is built from; every value named
  by the caller, none read from the environment.
- **position**: the opaque value a paged read returns to continue at the next
  page.
- **delivery**: one webhook request a forge sends.
- **reduction**: turning a delivery's body into forge-neutral events.
