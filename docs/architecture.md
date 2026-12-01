# Architecture

aflib is one Go module, `github.com/agent-fox-dev/aflib`, that holds the packages
more than one agent-fox program needs. It has four public packages, one
command, `issue`, and one internal package used only by tests,
`internal/testforge`. [`api.md`](api.md) maps the packages' exported identifiers and
[`cli.md`](cli.md) is the command's reference.

```
github.com/agent-fox-dev/aflib
├── doc.go          the root package aflib: a doc comment, no declarations
├── envelope/       the JSON envelope of the agent-fox commands, its tests
├── issuex/         the forge client, its tests
├── jobqueue/       the job queue, its tests
├── cmd/issue/      the issue command, its tests and its --schema golden
├── internal/testforge/  a forge registered only for issuex's external tests
├── api_test.go     root guard test: the exported-API golden
├── deps_test.go    root guard tests: the dependency guard and the layout
├── testdata/api/   the exported-API goldens, one per public package
├── testdata/fixtures/   fixtures of the guard tests
├── docs/           reference docs, generated Go docs, ADRs, errata, PRDs
├── .specs/         the spec packages
└── Makefile        the quality gate
```

## Packages and where they come from

`issuex` and `jobqueue` were copied, not rewritten: at the import the non-test files
were byte-identical to their source, and the test files differed only where an
import path had to change. Each arrived in one commit that names the source
repository and commit. This module is now the only copy, so their internals have
since been refactored here; their exported API is still the one they arrived with.
[`errata/01_import_issuex_and_jobqueue.md`](errata/01_import_issuex_and_jobqueue.md)
records the sources, the findings of the import and where the sources differed
from what the spec assumed.

| Package | Source repository | Directory | Commit |
|---|---|---|---|
| `issuex` | https://github.com/agent-fox-dev/agent-fox | `issuex/` | `84fb9b4785ba80a82559e8955aba25c433d6f89a` |
| `jobqueue` | https://github.com/agent-fox-dev/hub | `internal/jobqueue/` | `ce8e1b873b826b0ac319b28f16a09e30acb014b0` |

The requirement IDs in the copied tests and comments (`10-REQ-6.E3`,
`01-REQ-4.8`, `TS_03_29`, ...) refer to the spec archives of those repositories,
not to the specs of this one. The erratum says which archive each prefix belongs
to.

`envelope` and `cmd/issue` were written here, from
[PRD 02](prd/02-ship-an-issue-command.md), with no spec package;
[ADR 01](adr/01-ship-a-command-for-the-forge-client.md) is the decision to give
the module a command.

## Import graph

- `issuex` imports the **standard library only** (`net/http`, `net/url`,
  `encoding/json`, and `os/exec` for the `git remote get-url` fallback).
- `jobqueue` imports the standard library and `github.com/google/uuid`.
- **Neither package imports the other**, and neither imports anything from hub,
  agent-fox or AgentKit.
- `envelope` imports the standard library and `issuex`, whose value types its
  `IssueResult` reuses.
- `cmd/issue` imports the standard library, `envelope` and `issuex`. It adds no
  module.
- The tests of `jobqueue` also import `modernc.org/sqlite`, the pure-Go SQLite
  driver, which they open as the `database/sql` driver `sqlite`. No non-test file
  imports it.
- The root guard tests import the standard library only.

## Dependency allowlist

`go.mod` requires two modules directly, both at the versions hub pinned at
`ce8e1b8`:

| Module | Allowed in | Used by |
|---|---|---|
| `github.com/google/uuid` | non-test code, tests | `jobqueue/jobqueue.go` |
| `modernc.org/sqlite` | tests and `internal/` packages only | `jobqueue/testhelpers_test.go`, `jobqueue/recovery_test.go` |

Non-test code may import the standard library, `github.com/google/uuid` and the
packages of this module. Test files and `internal/` packages may also import
`modernc.org/sqlite`. There is no `replace` directive and no `go.work` is
committed.

`TestDependencies` (`deps_test.go`) enforces this inside `make check`: it fails
on a `replace` directive, on a direct requirement outside the allowlist, and on
an import outside it, naming the file and the directive or import.

**A new module needs a ruling here first.** Add a section under *Rulings* that
names the module, why it is needed and whether it is test-only; then add it to
`go.mod` and to `ruledIn` in `deps_test.go`. There are no rulings yet: no module
beyond the two above has been needed.

## Tests

- **Tests live next to the code**: `issuex/*_test.go`, `jobqueue/*_test.go`,
  `envelope/*_test.go` and `cmd/issue/*_test.go`. They need no network, token,
  forge or sibling repository. The `issuex` and `cmd/issue` tests use `httptest`
  servers on the loopback interface (the command's tests point `GITHUB_API_URL` or
  `GITLAB_API_URL` at a fake forge that records every request, and run `git` to
  make an origin remote where one is needed); the `jobqueue` tests use an
  in-memory SQLite database. `cmd/issue/testdata/schema.golden.json` pins
  `issue --schema`; `UPDATE_GOLDEN=1 go test -run TestSchemaGolden ./cmd/issue`
  rewrites it. No test checks `-short`, so `make test-short` and
  `make test` run the same tests.
- **Root guard tests**, package `aflib_test`:
  - `api_test.go`: `TestExportedAPI` renders the exported declarations of every
    public package (`go/build`, `go/parser`, `go/doc`, `go/format`, no `go doc`;
    a `package main` is a command, not a public package, and has no golden)
    and compares them with `testdata/api/<name>.golden`, where `<name>` is the
    package's directory with `/` replaced by `_` and `aflib` for the root. A
    mismatch, a package without a golden and a golden without a package all fail
    by name. `make api-golden` (`go test -run TestExportedAPI . -update`)
    rewrites the goldens on purpose.
  - `deps_test.go`: `TestDependencies` and `TestPackageLayout_TS_01_2`, which
    pins the public packages (`aflib`, `envelope`, `issuex`, `jobqueue`) and the
    commands under `cmd/` (`issue`).
- **Fixtures** of the guard tests are in `testdata/fixtures/`.
- Go files under `testdata/` are ignored by the go tool, and `make fmt` formats
  them like any tracked Go file.

## issuex lists and writes

How `issuex` reads a list and makes a write
([ADR 03](adr/03-page-every-list-and-make-writes-exact.md)):

- **One page per call.** Every list (`ListIssues`, `ListComments`,
  `ListChangedFiles`, `ListCheckRuns`, `ListReviews`) sends one forge request
  for one page of the size its caller asks (1 to 100), and returns the page
  with a position (`issuex/page.go`). A position is base64url JSON of what it
  is bound to (the read, the repository, the thread, the normalised filter,
  the page size) and the forge's page number, followed by the first 8 bytes of
  its SHA-256: the digest is no secret and only tells an edited position from
  one a read returned. Both forges page by page number, which is why a position
  is bound to its page size. A check-run position also carries the head SHA
  (GitHub) or pipeline id (GitLab) its first page read, and a position passed
  back whose head is not a full commit id, or whose pipeline is not a pipeline
  id, is refused before a request is sent. A GitLab review position carries
  how many approvals were listed, or, in the notes, `notes:<L>`, the size of
  the note pages it reads ([ADR 07](adr/07-page-reviews-as-a-consumer-pages-them-and-read-labels-before-writing.md)).
  A GitLab answer names its next page by `Link` (`rel="next"`, as its keyset
  pagination does) or by `X-Next-Page`. GitLab's
  changed files are read from the paged `merge_requests/:iid/diffs`.
- **Read-all forms** (`ReadAll*`) are one generic loop over a paged read,
  bounded by the caller's maximum. The issue command reads through them:
  `--limit` issues, 500 comments, 3,000 checks, reviews and files.
- **Path values.** Every owner, repository name and label placed in a request
  path goes through `pathSegment` (`issuex/github.go`): `url.PathEscape`, with
  a value `.` or `..` as `%2E` or `%2E%2E`. GitHub paths are built by
  `repoPath`; GitLab's `projectPath` escapes each group and the name with it
  and joins them with `%2F`.
- **Refusals before sending.** A size, filter value, position, maximum or
  update that cannot be sent is `ErrInvalidRequest`; a body or comment over the
  forge's registered limit (65,536 code points on GitHub, 1,000,000 on GitLab)
  is a `*BodyLimitError`; an update that sets only assignees on a forge that
  does not take them by name (GitLab) is `ErrUnsupportedForge`. The limit and
  the assignee rule are applied by the shared client (below), after the
  `ErrNoToken` check and before any request.
- **Updates** send exactly the fields an `UpdateIssueRequest` sets, an empty
  value included.
- **`EnsureLabel`** reads the label by name first
  (`GET /repos/{owner}/{repo}/labels/{name}`, `GET /projects/:id/labels/:title`),
  creates it only when the read answers 404, and reads it again when the create
  is refused because it exists meanwhile; both adapters share `ensureLabel`
  (`issuex/github_issues.go`). It never changes a label.
- **`RemoveLabel`** on GitHub reads the issue after a 404 to the removal, to
  tell an issue without the label (success) from one that does not exist.

## How issuex knows a forge

Every rule that differs between forges is in the forge's registration, an
`issuex.Forge` given once to `issuex.Register` by the forge's own package
([ADR 04](adr/04-register-every-forge-with-its-rules.md)); `issuex/registry.go`
holds the registry, a list in registration order behind a lock.

- **GitHub and GitLab** are registered in `init` of `issuex/factory.go`, GitHub
  first, from `githubForge()` (`issuex/github.go`) and `gitlabForge()`
  (`issuex/gitlab.go`).
- **Detection** (`tellForge` in `issuex/detect.go`) asks every registration:
  a named forge is looked up; else the API URL decides when exactly one
  forge's `RecognisesAPIURL` holds, else the remote host when exactly one
  forge's `RecognisesHost` holds. Two forges recognising a value is
  `ErrAmbiguousForge`, so the order of registration never decides. The
  default API URL of an empty `Config.APIURL` is the forge's `DefaultAPIURL`
  for the host.
- **Web URLs.** `IssueRef.URL`, `ParseIssueURL` and `ParseRemote` (and the
  `Env` forms, after the API URL variables) ask for the one forge that
  recognises the host (`forgeOfHost`) and use its `IssueURL` and
  `ParseIssueURL`.
- **The shared client.** `New` builds the adapter with the registration's
  `New` and wraps it in `registeredClient` (`issuex/client.go`), which refuses
  an operation the registration does not list, leaves a client without a
  token to its adapter's `ErrNoToken`, drops assignees for a forge that does
  not take them by name, and applies the registered body limit, all before
  the adapter sees the call. No adapter applies these rules itself.
- **Webhook deliveries.** A registration's `Webhook` is the forge's
  `*WebhookScheme` (`issuex/webhook.go`), set by `githubWebhook()`
  (`issuex/github_webhook.go`) and `gitlabWebhook()`
  (`issuex/gitlab_webhook.go`). `DeliveryForge` (`issuex/registry.go`) asks
  the schemes in registration order. The scheme's methods hold the rules every
  forge shares: the header looked up in any letter case, verification before
  identity under one `ErrDeliveryUnverified`, the id and event name, and one
  decoder that reads a body as exactly one JSON object and gives the
  repository and the sender; the forge's `Authenticates` and `Events` hold
  its signature check and its mapping to forge-neutral events. GitHub's
  and GitLab's mappings read the body again through an unexported
  dotted-path reader; a forge registered outside `issuex`, such as the test
  forge, reads it with `encoding/json`
  ([ADR 05](adr/05-verify-and-reduce-webhook-deliveries-in-the-adapter.md)).
  Payload fixtures of both forges are in `issuex/testdata/webhook/`.

`internal/testforge` registers a third forge, `testforge`, from outside
`issuex`: its adapter sends through the `Config`'s transport to its own
`httptest` server, and the external tests of `issuex` use it to show that a
forge no file of `issuex` names is listed, detected, built and held to its
registration, and that its webhook deliveries (its own `X-Testforge-*`
headers and `ticket` payload) are found, verified and reduced through the same
calls as GitHub's and GitLab's.

## The issue command

`cmd/issue` is `issuex` with a shell around it, in the interface of the
agent-fox commands ([`cli.md`](cli.md)). A call goes through these steps, in
`cmd/issue`:

1. **Flags** (`options.go`). The flags are parsed wherever they stand beside the
   one input; the form is the one form flag given; `check` refuses, before
   anything is read, two forms, a flag of another form, a value outside its set,
   a missing required flag and an input of the wrong kind. A refusal is a usage
   envelope, exit 2.
2. **Reference** (`ref.go`). The input becomes a target: a repository, and a
   number for a thread, with whether it is known to be a pull request. A URL is
   read with the environment step's `Env.ParseIssueURL` or `Env.ParseRemote`
   (`issuex.ReadEnv`), so a self-hosted host an API URL variable names is
   recognised; `owner/repo` is read with `ParseRepo`. Nothing is sent and
   nothing is run.
3. **Forge** (`forge.go`). The command reads the environment once with
   `issuex.ReadEnv`. A target with no repository takes the origin remote's
   (`Env.DetectRepo`). `Env.Config` decides the forge, the API URL and the token,
   with `--forge` as the request's forge (it must agree with a host), and
   `issuex.New` builds the client from that `Config`, so the token goes only
   where the environment step sends it
   ([ADR 02](adr/02-build-the-forge-client-from-explicit-configuration.md)).
4. **The form** (`call.go`). A read calls the client, and `issuex`'s read-all
   forms for its lists, and fills the result. A
   write form checks for a token, reads the thread (to know whether it is a pull
   request and its state) or, under `--dry-run`, the repository, then makes its
   writes in order, recording each as a side effect, and stops at the first
   that fails. `--dry-run` lists them instead. `--edit`, `--close` and
   `--reopen` read the thread back.
5. **The envelope** (`run.go`). Every path a program reads ends in one
   `envelope.IssueEnvelope` on stdout; `classify` maps `issuex`'s errors to a
   stage, a category and a fix hint: a failed request is an `*issuex.Error`,
   and its kind and status decide the category.

The command's version is set by `make install` with `-ldflags` (`main.version`,
`main.commit`, `main.buildTime`); a plain `go install` reports the module
version Go recorded.

## jobqueue caller contract

`jobqueue.New` takes a `*sql.DB` the **caller owns**; the queue never closes it
and registers no SQL driver. The caller:

- configures `PRAGMA journal_mode=WAL` and `PRAGMA busy_timeout` on the
  database **before** calling `InitSchema`. `InitSchema` does not set WAL mode,
  and concurrent workers may meet `SQLITE_BUSY` under load without it
  (`jobqueue/schema.go`);
- writes **idempotent handlers**: the crash recovery `Queue.Start` performs may
  dispatch a job whose handler had already partly run (the doc of `HandlerFunc`
  in `jobqueue/jobqueue.go`).

A consumer on another SQLite driver is unaffected, because only the tests name a
driver.

## Versioning

The module is versioned with `vX.Y.Z` tags, each cut by a human as a release
step, with a GitHub release of the same name. The first is `v0.9.0`, cut before
hub and agent-fox have switched to this module. Before 1.0, a breaking change
bumps the minor version and is recorded in the errata under `docs/errata/`.

## internal/ packages

`internal/testforge` is the one internal package: the test forge of
[How issuex knows a forge](#how-issuex-knows-a-forge), imported only by the
external tests of `issuex`. Like every `internal/` package it is left out of
the exported-API goldens and of `make doc`, and may import what test files
may. No copied test needed a helper from its source repository; a helper
copied from one under 01-REQ-4.3 of the first spec would live in
`internal/<helper>/` too, and be recorded here and in the erratum.

## Rulings

None.
