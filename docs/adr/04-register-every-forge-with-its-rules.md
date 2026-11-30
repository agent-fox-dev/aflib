# 04. Register every forge with its rules

**Status:** accepted
**Date:** 2026-11-30
**Related:** [PRD 03](../prd/03-make-issuex-embeddable-in-a-server.md),
[ADR 02](02-build-the-forge-client-from-explicit-configuration.md),
[ADR 03](03-page-every-list-and-make-writes-exact.md)

## Context

After ADR 03 a third adapter could be registered with `RegisterAdapter`, but
nothing else in `issuex` knew it existed. Detection read `github` or `gitlab`
in a host or an API URL, and a value that named neither was ambiguous. The
default API URL was a two-way switch. `IssueRef.URL`, `ParseIssueURL` and
`ParseRemote` knew GitHub's and GitLab's shapes only. The body limit was a
method of each adapter, and the rule that GitLab does not take assignees by
name lived in GitLab's `UpdateIssue`. An adapter written by another package
had to repeat those checks, and could forget them.

## Decision

**A forge is registered once, with every rule that differs between forges.**
`issuex.Register(issuex.Forge{...})` takes the forge's name, its host and API
URL rules, its default API URL for a host, its body limit, whether it takes
assignees by name, the operations of `Client` it supports, its web URL shapes
(build and read), the constructor of its adapter, and a place for its webhook
scheme, which no forge fills yet. `issuex.Forges()` lists the registrations
in order: GitHub, GitLab, then those of other packages. An `issuex.Operation`
names each of the 20 operations of `Client` that send a request;
`Authenticated` and `Close` are not operations.

- **Names.** A name is `a` to `z`, `0` to `9` and `-`. An empty name, another
  character, a name already registered or a registration without a
  constructor panics at registration and leaves the registry as it was: each
  is a programming error of the adapter package, found at start-up.
- **Lasting.** A registration can be neither removed nor replaced.
  `RegisterAdapter` is removed.

**Detection never decides by order.** A `Config` that names a forge gets it,
or `ErrUnsupportedForge` when it is not registered. Otherwise the API URL
decides when exactly one registration recognises it; when two or more do,
`New` refuses with `ErrAmbiguousForge` naming the URL and does not look at the
remote. When none does, the host of the remote decides the same way. The
default API URL is the forge's own for that host. A web URL or a remote is
read only on a host exactly one forge recognises, in that forge's shape. An
`IssueRef` whose host is empty is GitHub's, on `github.com`, and one whose
host no forge or two forges recognise takes GitHub's shape.

**`New` returns one shared client for every forge.** It wraps the adapter the
registration builds and applies the registration's rules before the adapter
sees a call, so no adapter applies them itself. A call is refused in this
order:

1. An operation the registration does not list is `ErrUnsupportedForge`
   naming the forge and the operation, with the operation's zero result.
2. A write from a client without a token goes to the adapter, which refuses
   it with `ErrNoToken`, as every write without a token was refused first
   before.
3. An update that sets nothing, or a state other than `open` or `closed`, is
   `ErrInvalidRequest`.
4. A forge that does not take assignees by name gets no assignees, in a new
   issue or an update. An update that sets nothing else is
   `ErrUnsupportedForge` naming the forge.
5. A body or comment longer than the registration's limit, in code points, is
   a `*BodyLimitError`, on the six writes that carry one: the body of a new
   issue, an update or a pull request, the comment of `CloseIssue`,
   `AddComment` and `PostReviewComment`. `MaxBodyLength(c)` reports that
   limit; a client that is not `New`'s, such as `NoOpClient`, still gets
   GitHub's.

Nothing is sent for a refused call. GitHub and GitLab list every operation,
with limits of 65,536 and 1,000,000; GitLab does not take assignees by name.
The adapters' `MaxBodyLength` methods and their own body and assignee checks
are removed. `BodyLimiter`, `BodyLimitError` and the two limit constants stay.

**A test forge proves the registry from outside `issuex`.** The internal
package `internal/testforge` registers `testforge` in `init`: a host or API
URL that holds `testforge` is its, so no real host is ever claimed; its
default API URL is `https://<host>/tf-api`; its limit is 10; it does not take
assignees by name; it supports every operation but `MergePullRequest`; its
web URLs are `/<owner>/<name>/tickets/<n>` and `/changes/<n>`. Its adapter
sends real HTTP through the `Config`'s transport, and applies no limit, no
assignee rule and no operation list of its own, so that a test of it shows
the shared client's rules. Its `Server` answers it. Only the external tests
of `issuex` import it; no file of `issuex` names it.

## Consequences

- A forge added to aflib reaches every program that uses `issuex` through its
  registration alone: detection, default API URL, web URLs, limits and
  operations need no change to `issuex` or to the program.
- `New`'s client is not the adapter's type. Code that asserted
  `*githubClient` or `*gitlabClient` on it unwraps the shared client first;
  only the package's own tests did.
- GitHub's and GitLab's answers and their order of refusals are unchanged,
  except on a host or an API URL that both name. A host such as
  `github-gitlab.example.com` is no forge's: `ParseRemote` and
  `ParseIssueURL` refuse it and `IssueRef.URL` gives GitHub's shape, where
  GitLab's shape was given before.
- `New` hands out only the shared client: a registration's constructor that
  fails gives its error, prefixed with the forge's name, and no client; one
  that builds no client is `ErrUnsupportedForge`; a forge with no default API
  URL, given none, is `ErrInvalidConfig`.
- The shared client trusts an adapter's `Authenticated()`: a write from a
  client that reports no token goes to the adapter unchecked, so that
  GitHub's and GitLab's `ErrNoToken` stays the first refusal. An adapter that
  reports no token must refuse writes itself, as GitHub's, GitLab's and the
  test forge's do.
- A host that both `GITHUB_API_URL` and `GITLAB_API_URL` name is a forge's
  for `Env.ParseRemote` and `Env.ParseIssueURL`, which read its URLs in the
  shape either forge writes, as before.
- `issuex.Env` keeps its five GitHub and GitLab variables. For another forge
  it gives no API URL variable and no token, so no GitHub or GitLab credential
  goes to that forge's default API URL.
- The API changes within v0: `RegisterAdapter` is removed, and `Forge`,
  `WebhookScheme`, `Operation` with its constants, `Register` and `Forges`
  are added.
