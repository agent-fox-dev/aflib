# 02. Build the forge client from explicit configuration

**Status:** accepted
**Date:** 2026-11-30
**Related:** [PRD 03](../prd/03-make-issuex-embeddable-in-a-server.md),
[ADR 01](01-ship-a-command-for-the-forge-client.md)

## Context

`issuex` came from agent-fox shaped for a command line. Building a client read
`GITHUB_TOKEN`, `GH_TOKEN`, `GITLAB_TOKEN`, `GITHUB_API_URL` and
`GITLAB_API_URL` for any `Options` field left empty, so an empty token meant
"the process's token", not "no credential". Forge detection could run
`git remote get-url origin`. Every failed request was one `HTTPError`, which
did not tell a timeout from a refused redirect or an unreachable host, and
dropped the forge's body. Each adapter made its own `http.Client`: GitHub used
Go's redirect policy, GitLab removed `PRIVATE-TOKEN` across hosts, and a
supplied client was used as it was. A rate-limit wait of up to 120 seconds
could outlive any deadline the caller had.

A server that serves many repositories, each with its own credential, cannot
use a client like that. It needs to say exactly what a client uses. It must
not send its own process's token by accident. It needs one set of request
rules it can promise its callers, and failures it can map to its own answers.

## Decision

**A client is built only from what its caller names.** `issuex.New(Config)`
takes the forge, the API URL, the token, the user agent, the transport, the
clock, the wait, the deadline of one request, the body limit, and the
repository and remote URL (`issuex/options.go`). An empty field takes a fixed
default, never a value from the environment:

- the forge's default API URL for the host of `Repo`, else of `RemoteURL`;
- no credential;
- user agent `agent-fox`;
- `http.DefaultTransport`;
- `time.Now`, and a wait that ends with the context;
- 30 seconds;
- 8 MiB.

With no forge named, the API URL decides, then the remote URL's host, each by
`github` or `gitlab` in its name. If neither decides, `New` returns
`ErrAmbiguousForge`; an unknown forge is `ErrUnsupportedForge`. An API URL
that is not an absolute `https` or `http` URL with a host, or that has
userinfo, a query or a fragment, is `ErrInvalidConfig`, and its message never
repeats a password. `New` reads no environment variable and starts no
subprocess. The no-op client stays `NewNoOp`: a `Config` has no switch for it.

**Reading the environment is a separate step.** `issuex.ReadEnv()` reads the
five variables once and returns an `Env` (`issuex/env.go`). `Env.Config`
turns an `EnvRequest` into a `Config` using the precedence of before: the
host an API URL variable names, then the host's own name, then the forge the
environment alone configures, then the origin remote of a directory. The
token rule is also unchanged: a token goes only to the host it is configured
for. `Env.DetectRepo`, `Env.ParseRemote` and `Env.ParseIssueURL` are the
environment-aware forms. The plain `ParseRemote` and `ParseIssueURL`
recognise a host by its name only. `issuex/env.go` is the only file of
`issuex` that reads a variable or runs `git`, so a server never reaches the
environment by leaving a field empty.

**Every request follows one set of rules** (`issuex/transport.go`), the same
on every forge:

- it carries the configured user agent and the forge's own headers;
- it carries the credential only when a token is configured;
- it goes through the one `http.Client` of its client, built around the
  configured transport;
- it follows a redirect only to the same scheme, host and port, at most 10
  times; a refused redirect's target is never requested;
- the whole answer (connecting, the body, a rate-limit wait and its retry) is
  bounded by one deadline;
- the body is read up to the limit;
- a rate limit is retried once, through the configured wait, when the wait
  the forge states fits in what is left of the deadline. The stated wait is
  `Retry-After` plus one second, else the reset header's instant by the
  configured clock plus one second.

**Every failed request is an `*issuex.Error` of exactly one `Kind`**
(`issuex/errors.go`):

| Kind | When |
|---|---|
| redirect | a redirect to another origin, or an 11th |
| timeout | no complete answer within the deadline |
| rate limited | 429, or 403 with no requests remaining or naming a secondary rate limit, without a wait that fits, or limited again on the retry |
| status | any other answer of 400 or more |
| unreadable | a short body, a body over the limit below 400, or an answer that does not decode |
| unreachable | DNS, TCP or TLS failure |

The error carries `Status`, `Header` and the `Body` cut at the limit where the
forge answered, and `RetryAfter` where it stated a wait. `IsNotFound`,
`IsConflict`, `IsRateLimited` and the sentinels `ErrNotFound`, `ErrConflict`
and `ErrRateLimited` answer for an `*Error` as they did for the same answer.
`Error()` never includes the body, a `Location` or the configured token. The
caller's own context ending is not a failed request: it is returned as the
context's error, and a request's timeout does not satisfy
`errors.Is(err, context.DeadlineExceeded)`.

**The API breaks, once.** `Options`, `NewWithOptions`, the one-argument
`New`, `NewGitHub`, `NewGitLab`, `DetectForge`, the package-level
`DetectRepo`, `HTTPError`, `HTTPErrorFromResponse`, `HandleResponse`,
`HandleResponseStatus`, `SetGitHubSleep` and `SetGitLabSleep` are removed.
Keeping one client shape is cheaper than keeping two, and v0 allows the
break. `RegisterAdapter` stays, its factory now taking the resolved `Config`,
until the forge registry replaces it.

## Consequences

- ADR 01's command reads the environment through the step: `cmd/issue`
  builds its client with `ReadEnv`, `Env.Config` (its `--forge` as the
  request's forge) and `New`, and parses references with the `Env` parsers.
  Every documented form, flag, variable and envelope keeps its meaning.
  `classify` maps the six kinds: a refused credential (401 or 403) is
  `auth`; 404 and other answers below 500 are `input`; a conflict is
  `conflict`; 5xx, a rate limit, a request's timeout, an unreachable forge,
  an unreadable answer and a refused redirect are `api`. Only the end of
  `--timeout` is `aborted`.
- Two cases that were not documented now behave differently in the command:
  - a malformed `GITHUB_API_URL` or `GITLAB_API_URL` is refused before any
    request, at stage `forge` (category `api`, as the request's failure was
    before);
  - a remote whose host names both `github` and `gitlab` is refused as
    `ErrAmbiguousForge`, where it used to fall through to the environment.
- A 2xx answer over the body limit now fails as `unreadable`; it used to be
  cut silently at 8 MiB. The exported `ReadResponse`, `ReadResponseBody` and
  `LimitResponseBody` keep their old cutting behaviour for callers that read
  a body themselves.
- A rate-limit wait no longer has its own 120-second cap. It is bounded by the
  request's deadline, so a request never outlives that deadline.
- A caller that needs a stricter rule than `https` or `http` (for example,
  `https` only) applies it before calling `New`.
- Consumers (`spec`, `agent-fox`) move to the new API when they upgrade aflib.
