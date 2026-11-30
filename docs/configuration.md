# Configuration

aflib has no configuration file. Only `issuex` reads the environment, and only
in one place: `issuex.ReadEnv` (`issuex/env.go`). A client built with
`issuex.New` from a `Config` reads no variable and starts no subprocess; an
empty `Config` field takes its default, never a value from the environment.
`jobqueue` is configured by the options passed to `jobqueue.New` and reads **no
environment** variable, and `envelope` reads none either. The `issue` command
reads the environment through `issuex.ReadEnv` and nothing else (see *The issue
command* below); its flags are in [`cli.md`](cli.md#flags).

## Environment read by issuex.ReadEnv

`ReadEnv` reads five variables once and returns an `Env`. `Env.Config` turns a
request (`EnvRequest`: the repository, an optional forge, the remote URL, the
directory and the user agent) into an explicit `Config` for `issuex.New`.
`Env.ParseRemote` and `Env.ParseIssueURL` also use the two API URL variables,
to recognise the host of a self-hosted forge. The package functions
`ParseRemote` and `ParseIssueURL` read no variable and recognise a host only by
the rules of the registered forges: `github` or `gitlab` in its name for the two
built-in forges.

| Variable | Meaning | Read in |
|---|---|---|
| `GITHUB_API_URL` | API base URL of GitHub or of a GitHub Enterprise server. Default `https://api.github.com`. | `ReadEnv` (`issuex/env.go`) |
| `GITHUB_TOKEN` | Token for GitHub. | `ReadEnv` |
| `GH_TOKEN` | Token for GitHub, used only when `GITHUB_TOKEN` is empty. It is the variable the `gh` CLI uses; nothing here runs `gh`. | `ReadEnv` |
| `GITLAB_API_URL` | API base URL of GitLab or of a self-hosted GitLab. Default `https://gitlab.com/api/v4`; the GitLab adapter appends `/api/v4` when it is missing. | `ReadEnv` |
| `GITLAB_TOKEN` | Token for GitLab. | `ReadEnv` |

## A client without the environment

`issuex.New(Config)` uses what the `Config` names and these defaults for what
it leaves empty (`withDefaults` in `issuex/options.go`):

| Field | Default |
|---|---|
| `APIURL` | the registered default of the forge for the host of `Repo`, else of `RemoteURL`: `https://api.github.com` for `github.com` or no host, `https://<host>/api/v3` for another GitHub host, `https://gitlab.com/api/v4` for `gitlab.com` or no host, `https://<host>/api/v4` for another GitLab host |
| `Token` | none: no credential header is sent |
| `UserAgent` | `agent-fox` |
| `Transport` | `http.DefaultTransport` (its proxy rule is Go's) |
| `Now` | `time.Now` |
| `Wait` | a timer that ends when the context ends |
| `Timeout` | 30 seconds for one request's whole answer, a rate-limit wait and its retry included |
| `MaxResponseBytes` | 8 MiB (8,388,608 bytes) |

With no `Forge` named, the API URL decides when exactly one registered forge
recognises it (GitHub and GitLab: `github` or `gitlab` in the URL), else the
host of `RemoteURL` when exactly one forge recognises it. If neither decides,
or two forges recognise the value, the result is `ErrAmbiguousForge` and
nothing is sent; the order the forges were registered in never decides. An API URL that is not an
absolute `https` or `http` URL with a host, or that has userinfo, a query or a
fragment, is `ErrInvalidConfig`.

## Precedence of the environment step

When `Env.Config` derives the API address from a host (the request's remote
URL, its repository, or the origin remote), the environment's token is sent
only to the host it is configured for. That is the host named by
`GITHUB_API_URL` or `GITLAB_API_URL` (the same host, or `api.<host>`), or the
public forge (`github.com`, `gitlab.com`) while that forge's API URL variable
is unset. Any other host gets its own API address and no token (`Env.endpoint`
in `issuex/env.go`). A self-hosted instance that the variable does not name is
one such host. The public forge while the variable names an enterprise server
is another. `GITHUB_TOKEN` is used before `GH_TOKEN`.

## How the environment step decides the forge

`Env.Config` decides, in this order (`Env.resolve` in `issuex/env.go`):

1. The host of the request's remote URL, else of its repository. A host is
   classified by `GITHUB_API_URL` or `GITLAB_API_URL` when one names it, then
   by the registered forge that recognises it (`github` or `gitlab` in its
   name). A forge the request names must be that host's.
2. For a repository without a host: the forge the request names. The five
   variables are GitHub's and GitLab's: a request naming another registered
   forge gets that forge's default API URL and no token.
3. The environment: only GitHub variables set (`GITHUB_API_URL`,
   `GITHUB_TOKEN`, `GH_TOKEN`) means GitHub, only GitLab variables set
   (`GITLAB_API_URL`, `GITLAB_TOKEN`) means GitLab. With both or neither set,
   the next step decides.
4. The origin remote of the request's directory, or of the working directory
   when it is empty.

A host that no registered forge recognises, or two do, and that neither API URL
variable names, is `ErrAmbiguousForge`; `Env.Config` then returns no configuration, and no request
is sent to it. A self-hosted GitLab or GitHub is named with `GITLAB_API_URL` or
`GITHUB_API_URL`.

## Fallbacks

- **`git remote get-url`**. `Env.DetectRepo` (`issuex/env.go`) runs
  `git -C <dir> remote get-url origin` and parses the output. It is the only
  subprocess `issuex` starts. When `git` is missing, the directory is not a
  repository or there is no `origin`, detection reports no repository, and the
  result is `ErrAmbiguousForge`.
- **No `gh` probe.** There is no `gh` CLI probe: nothing runs `gh`, and
  `GH_TOKEN` is read as a variable only.

## A server sets everything explicitly

A program that holds its own credentials builds each client with
`issuex.New(Config{…})`, naming the forge, the API URL and the token (or no
token), and never calls `ReadEnv`. Its process's forge variables then play no
part: a `Config` with no token sends no credential, whatever `GITHUB_TOKEN` or
`GITLAB_TOKEN` hold. A command line that wants the variables calls
`ReadEnv().Config(…)` and passes the result to `New`.

## The issue command

`issue` reads no variable of its own. Every variable it depends on is one of the
five above, read by `issuex.ReadEnv` when the command builds its client
(`Env.Config`, then `issuex.New`), and the rules above decide where a token is
sent. In particular:

- **The token comes from the environment only.** There is no `--token`: a token
  in argv is visible in the process list. A write form without a token is
  refused before anything is read, with `fix_hint.env` naming `GITHUB_TOKEN` and
  `GH_TOKEN`, or `GITLAB_TOKEN`. A read of a public repository needs none.
- **`--dir`** (default `.`) is the request's directory: the working tree whose
  origin remote names the repository for a short reference (`42`, `#42`, `!7`)
  or a form with no input, and decides the forge when nothing else does. `git`
  is run only then.
- **A self-hosted forge** is named with `GITHUB_API_URL` or `GITLAB_API_URL`; a
  URL or remote on a host neither names, and whose name holds neither `github`
  nor `gitlab`, is refused and nothing is sent to it. A malformed API URL
  variable is refused before anything is sent (stage `forge`).
- **`--forge github|gitlab`** is the request's forge. For a repository named
  without a host (`owner/repo`) it decides the forge, before the environment and
  the origin remote (step 2 above). That forge's own variables then apply (GitHub: `GITHUB_API_URL`, `GITHUB_TOKEN`, `GH_TOKEN`;
  GitLab: `GITLAB_API_URL`, `GITLAB_TOKEN`). With a host, `--forge` must agree
  with it.
- **`--timeout`** (default `2m`) bounds the whole call; each request is also
  bounded by `issuex`'s own deadline of 30 seconds (`Config.Timeout`'s
  default), which includes a rate-limit wait.
