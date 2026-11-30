# Erratum: the forge registry of issuex (spec 04)

Spec: `.specs/04_issuex_forge_registry`. This file records the breaking change
the package makes to the exported API of `issuex`, and each place where the
code differs from what the spec says or assumed. The rules the code follows
are in [ADR 04](../adr/04-register-every-forge-with-its-rules.md).

## Breaking change (v0)

- `issuex.RegisterAdapter(ForgeType, func(Config) (Client, error))` is
  removed. A forge is registered with `issuex.Register(issuex.Forge{...})`,
  whose `New` field is the constructor `RegisterAdapter` took.
- The client `issuex.New` returns is no longer the adapter's own type: it is
  the shared client that applies the registration's rules. Nothing exported
  named the adapters' types, so only a type assertion on an unexported type
  could have relied on it.
- `MaxBodyLength` methods of the GitHub and GitLab clients are gone;
  `issuex.MaxBodyLength(c)` reports the same limits through the shared
  client.

Added: `Forge`, `WebhookScheme`, `Operation` and its 20 constants,
`Register` and `Forges`.

## Where the code differs from the spec

- **A host two forges recognise is no forge's.** The spec requires that
  GitHub and GitLab answer as before (REQ-1.5) and that a value naming two
  forges is ambiguous (Goal 2). On a host whose name holds both `github` and
  `gitlab` (`github-gitlab.example.com`) the two meet: `ParseRemote`,
  `ParseIssueURL` and their `Env` forms now refuse it, and `IssueRef.URL`
  gives GitHub's shape for it, where GitLab's was given before. `New` already
  refused such a value. The code follows the ambiguity rule
  (`forgeOfHost` in `issuex/registry.go`). A host that both `GITHUB_API_URL`
  and `GITLAB_API_URL` name is still read by `Env.ParseIssueURL` and
  `Env.ParseRemote` as before.
- **The environment step's variables stay GitHub's and GitLab's.** For an
  `EnvRequest` that names another registered forge, `Env.Config` gives that
  forge's registered default API URL and no token (`Env.apiURL` and
  `Env.token` in `issuex/env.go`): without that, a GitHub token would go to
  another forge's API.
- **The test forge has a request loop of its own.** PATH-1 lists "the shared
  request loop" among its real components. That loop (`issuex/transport.go`)
  is unexported, and no file of `issuex` may name the test forge, so
  `internal/testforge` sends through `Config.Transport` itself; what every
  forge's calls share is the client `New` returns (`registeredClient` in
  `issuex/client.go`).
- **`WebhookScheme` is an empty struct.** The spec leaves the webhook scheme
  to package 05 (handoff H-1); the field exists and no forge sets it.
- **What `New` refuses besides the spec's cases.** A registration whose
  constructor fails gives that error, prefixed with the forge's name, and no
  client; one that builds no client is `ErrUnsupportedForge`; a forge with no
  registered default API URL, given none in the `Config`, is
  `ErrInvalidConfig`. The spec says nothing of these registrations.
