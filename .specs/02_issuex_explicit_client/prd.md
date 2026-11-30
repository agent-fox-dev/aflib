---
spec_id: "02"
spec_name: "issuex_explicit_client"
title: "Build an issuex client from explicit configuration"
status: "active"
created_at: "2026-11-30T17:18:15Z"
intent_hash: "868d9c4ccb4f68cc596e701dd02d6a3954ffb017b37fd356a51e0023c344b0f5"
contract_hash:
  requirements.json: "d8527817eda93ce520d1199476d7bba113e9f0568dee8fbd6ab13a70939e173a"
  tasks.json: "b712bedc4b93266a311bb4e567cf0f5d9c8cb3032484b9d92af2c6ebfb1a65f3"
schema_version: 3
source: "docs/prd/03-make-issuex-embeddable-in-a-server.md"
---

# Build an issuex client from explicit configuration

## Intent

`issuex` is the one forge client of the agent-fox programs, and today it is
shaped for a command line: building a client reads its token and API address
from the process environment, a failure is one error type, and each adapter
sets its own request rules. A server that serves many repositories with a
credential each cannot use it. This package makes an `issuex` client something
built only from what its caller names, sending every request under one set of
rules a server can rely on and reporting every failed request as exactly one
of six kinds, while the command line keeps its environment variables through
one separate step that reads them.

## Goals

1. Building a client and using it reads no environment variable and starts no
   subprocess: with `GITHUB_TOKEN`, `GH_TOKEN`, `GITLAB_TOKEN`,
   `GITHUB_API_URL` and `GITLAB_API_URL` all set, a client configured with no
   credential sends no `Authorization` and no `PRIVATE-TOKEN` header and calls
   the configured API URL.
2. Every request follows the same rules on every forge: the caller's
   transport, same-origin redirects only (at most 10), one deadline for the
   whole answer, a body limit, and one rate-limit retry that fits in the
   deadline and ends with the context.
3. A failed request reports exactly one of six failure kinds, with the forge's
   status, headers and body (cut at the body limit) where the forge answered;
   no failure message carries the credential.
4. `cmd/issue` keeps every form, flag and environment variable it documents
   today, on the new API, in the same change.

## Non-goals

- **Paged reads and the changed writes.** Lists read one page at a time, the
  read-all forms, an update that clears, path escaping, the body limit check
  and ensure-label are package 03, `issuex_paged_reads_and_writes`. The list
  and update methods of `Client` do not change here.
- **The forge registry.** Registration of a forge with its detection rule,
  default API URL, limits and capabilities is package 04,
  `issuex_forge_registry`. Here detection knows GitHub and GitLab by the
  rules `issuex/detect.go` has today, without the environment.
- **Webhook deliveries.** Recognising, verifying and reducing deliveries is
  package 05, `issuex_webhook_deliveries`.
- **A third forge.** Forgejo, Gitea and Bitbucket adapters are later PRDs.
- **Migrating `spec` and `agent-fox`.** They move when they upgrade aflib, in
  their own repositories. Parley's move is Parley's PRD 24.
- **New operations.** The operations of today's `Client` are the set.
- **`jobqueue`.** It does not change.

## Background

`issuex` (`issuex/`, about 3,400 lines plus tests, standard library only) was
imported from agent-fox by spec 01; `cmd/issue` (ADR 01) is a shell around it,
and `envelope` describes its output.

What stands between it and a server today, in the area of this package:

- **Environment.** `detectForge`, `classifyHost`, `hostEndpoint` and
  `envToken` (`issuex/detect.go`), `NewGitHub` (`issuex/github.go`),
  `NewGitLab` (`issuex/gitlab.go`) and `isSupportedHost` behind `ParseRemote`
  and `ParseIssueURL` (`issuex/parse.go`) read the five variables above; an
  empty `Options.Token` falls back to the environment's token, so a caller
  meaning "no credential" sends its process's token. `DetectRepo` runs
  `git remote get-url`. `docs/configuration.md` documents the precedence.
- **Failures.** `HTTPError` (method, path, status, message, rate-limit
  headers) and the sentinels of `issuex/errors.go`; a timeout, a refused
  redirect and an unreachable host are not told apart, and the forge's body is
  dropped.
- **Requests.** `forgeHTTP.do` (`issuex/transport.go`) reads up to 8 MiB and
  retries a rate limit once when the wait is at most 120 seconds, through a
  `func(time.Duration)` set with `SetGitHubSleep` or `SetGitLabSleep`; the
  default `http.Client` has a 30-second timeout and a supplied one is used as
  it is; GitHub uses Go's redirect policy and GitLab `dropTokenAcrossHosts`;
  the user agent defaults to `agent-fox`.
- **The command.** `connect` in `cmd/issue/forge.go` builds its client with
  `issuex.NewWithOptions`, `NewGitHub` or `NewGitLab` after
  `issuex.DetectForge`, and `classify` maps `*issuex.HTTPError` to the
  envelope's error categories.

The checks are `make check` (gofmt, `go vet`, golangci-lint when installed,
`go test -short ./...`); the exported-API golden
(`testdata/api/issuex.golden`, `make api-golden`) and the generated docs
(`make doc`) are regenerated deliberately by this change.

## Requirements

### Explicit configuration

A client is built by `issuex.New` from an `issuex.Config` its caller names:
the forge (`github` or `gitlab`), the API URL, the credential (a token, or
none), the user agent, the HTTP transport, the clock, the wait, the deadline
of one request, the body limit, and the repository and remote URL the caller
works on. Building and using it reads no environment variable and runs no
subprocess. A setting left empty takes its default: the forge's default API
URL for the repository's host (`https://api.github.com` for `github.com`,
`https://<host>/api/v3` for another GitHub host,
`https://gitlab.com/api/v4` for `gitlab.com`, `https://<host>/api/v4` for
another GitLab host, the public forge when no host is known), no credential,
user agent `agent-fox`, a deadline of 30 seconds, a body limit of 8 MiB
(8,388,608 bytes). With no credential a request carries no credential header.

When the forge is not named, it is detected: an API URL that names exactly
one forge decides; else a remote host that names exactly one decides.

Failures, each before anything is sent:

- A forge name that names no forge: `ErrUnsupportedForge`, naming it.
- An API URL that is not an absolute `https` or `http` URL with a host, or
  that has userinfo, a query or a fragment: `ErrInvalidConfig`, naming the
  URL with any userinfo removed.
- No forge named, and the API URL and the remote name no forge or more than
  one: `ErrAmbiguousForge`, naming the host.

### The environment step

A separate step builds a configuration from the environment: it reads
`GITHUB_API_URL`, `GITHUB_TOKEN`, `GH_TOKEN`, `GITLAB_API_URL`,
`GITLAB_TOKEN` and the working tree's origin remote with today's precedence
and its rule that a token goes only to the host it is configured for
(`docs/configuration.md`), and returns the configuration; it is the only part
of `issuex` that reads the environment or runs `git`. It also recognises, in a
remote or an issue URL, a self-hosted host that `GITHUB_API_URL` or
`GITLAB_API_URL` names, which the plain `ParseRemote` and `ParseIssueURL` no
longer do. When nothing decides the forge it fails with `ErrAmbiguousForge`
and returns no configuration.

### Request rules

Every request a client sends:

- carries the configured user agent and the forge's own headers, and the
  credential only to the configured API URL's scheme, host and port;
- goes through the caller's transport, whose proxy setting is kept;
- follows a redirect only to the same scheme, host and port, at most 10
  times; the target of a refused redirect is never requested;
- is answered completely, body included, within the deadline, or fails;
- has its body read up to the body limit;
- when rate limited, is retried once if the forge states a wait that fits in
  what is left of the deadline; the wait ends when the context is cancelled,
  and the cancellation is the result.

### Typed failures

A failed request is an `*issuex.Error` of exactly one kind:

| Kind | When | Carries |
|---|---|---|
| redirect | a redirect to another scheme, host or port, or more than 10 | the cause |
| timeout | no complete answer within the deadline, connecting included | the cause |
| rate limited | rate limited with no stated wait, a wait that does not fit, or again on the retry | status, headers, body, the stated wait when there was one |
| status | any other answer of 400 or more | status, headers, body cut at the limit |
| unreadable | a body that cannot be read, or a body over the limit on an answer below 400 | status, headers, the cause |
| unreachable | DNS, TCP or TLS failure | the cause |

A 429 is rate limited. A 403 is rate limited when it reports no remaining
requests or names a secondary rate limit, and status otherwise. `IsNotFound`,
`IsConflict` and `IsRateLimited` answer for these kinds as they do today for
the same answers. No message carries the credential.

### The issue command

`cmd/issue` builds its client through the environment step and `issuex.New`,
and maps the six failure kinds to the envelope's error categories, so every
form, flag and environment variable `docs/cli.md` and `docs/configuration.md`
document keeps its meaning and its envelope.

### Flows

- **A server builds a client with no credential.** With `GITHUB_TOKEN` and
  the four other variables set, a server builds a GitHub client from a
  configuration with an API URL and no credential and reads a repository; the
  forge saw the request at the configured URL, with the configured user agent
  and no `Authorization` header.
- **The command keeps working.** `issue` run with `GITHUB_TOKEN` and
  `GITHUB_API_URL` set reads an issue with the envelope it writes today; the
  forge saw the token.
- **The exported API is accepted on purpose.** A developer runs
  `make api-golden`, `TestExportedAPI` rewrites
  `testdata/api/issuex.golden`, and `make check` passes.

## Design Decisions

1. The API breaks in v0.10.0 rather than growing beside the old one: one
   client shape is cheaper to keep than two, and v0 allows it (the user's
   decision). `Options`, `NewWithOptions`, the one-argument `New`,
   `NewGitHub`, `NewGitLab`, `DetectForge`, `HTTPError`,
   `HTTPErrorFromResponse`, `HandleResponse`, `HandleResponseStatus`,
   `SetGitHubSleep` and `SetGitLabSleep` are removed by this package.
2. Reading the environment is a separate step that returns a configuration,
   not part of building a client, so a server never reaches it by leaving a
   field empty and a command line keeps its variables.
3. An API URL may be `https` or `http` (the user's decision); a consumer with
   a stricter policy applies it itself.
4. A rate-limit wait is bounded by the request's deadline instead of 120
   seconds, so a request never outlives its deadline. The stated wait is
   today's: the seconds of `Retry-After`, else the time until the reset
   header's instant by the configured clock, plus one second.
5. The work of PRD 03 is four packages (the user's decision): this one, then
   03 `issuex_paged_reads_and_writes`, 04 `issuex_forge_registry` and 05
   `issuex_webhook_deliveries`, implemented in that order.
6. The new names are `issuex.Config`, `issuex.New(Config)`,
   `issuex.ReadEnv()` returning an `issuex.Env` (the environment step, with
   `Config`, `ParseRemote`, `ParseIssueURL` and `DetectRepo` on it),
   `issuex.Error` with `issuex.Kind`, and the sentinel `ErrInvalidConfig`:
   later packages and the command refer to them, so they are fixed here.
7. The caller's context ending is not a failed request: a cancelled context,
   or one past its own deadline, is returned as the context's error
   (`errors.Is(err, ctx.Err())`), not as a kind. The timeout kind is the
   configured deadline of one request.
8. "Reads no environment variable" is about the five forge variables and
   every other variable `issuex` itself would read. A transport the caller
   supplies keeps its own proxy rule, and the default transport is
   `http.DefaultTransport`, whose proxy rule is Go's.
9. The no-op client stays reachable through `NewNoOp` only; a `Config` has no
   switch for it, because a configuration that names a forge and sends
   nothing is two meanings in one value.
10. The plain `ParseRemote` and `ParseIssueURL` recognise a host by its name
    (`github` or `gitlab` in it) and nothing else; a self-hosted host named
    only by an API URL variable is recognised by the environment step. This
    is what makes them free of the environment.
11. The GitLab adapter keeps appending `/api/v4` to an API URL that lacks it,
    as today: it is the adapter's rule, not the environment's.

## Dependencies

- `.specs/01_import_issuex_and_jobqueue` (active, 10 of 10 tasks done): the
  `issuex` it imported changes; its intent does not.
- ADR 01 (`docs/adr/01-ship-a-command-for-the-forge-client.md`): the command
  reads the environment through the new step.
- Parley PRD §12 (`parley/docs/prd/12_forge.md`), FRG-FR-008, FRG-FR-009 and
  FRG-FR-029: the source of the request rules and failure kinds adopted here.

## Verified External API

Standard library only. Read in the Go 1.27 standard library:
`net/http.Client.CheckRedirect`, `net/http.RoundTripper`,
`net/http.ErrUseLastResponse`, `context.WithTimeout`.

## Glossary

- **adapter**: the code of one forge behind the forge-neutral client.
- **explicit configuration**: what a client is built from; every value named
  by the caller, none read from the environment.
- **environment step**: the one part of `issuex` that reads the five
  variables and runs `git`, and returns an explicit configuration.
- **kind**: one of the six ways a request fails.
