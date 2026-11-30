---
spec_id: "04"
spec_name: "issuex_forge_registry"
title: "Register every forge of issuex with the rules that differ between forges"
status: "active"
created_at: "2026-11-30T17:31:33Z"
intent_hash: "aacb0d65e34d7e5d775b75bc74aaa3d543f96ac6bbefdc1652a600dcbf00d7a8"
contract_hash:
  requirements.json: "254b9ec5d21ea5a9b0a0a95d8d828623ae1858af9a951ec709ed660c089be994"
  tasks.json: "f9e6d25b856aa014e0b1cf13fbe6473ba8162f37ede517baf2867b20289384b3"
schema_version: 3
source: "docs/prd/03-make-issuex-embeddable-in-a-server.md"
---

# Register every forge of issuex with the rules that differ between forges

## Intent

Every forge `issuex` supports should be available to every program that uses
it, and a forge added to aflib should reach those programs without a change to
them or to `issuex` itself. Today a third adapter can be registered but is
never detected, because detection, default addresses, limits and web URLs
know only GitHub and GitLab by name. This package puts every rule that
differs between forges into the forge's registration, so that a forge
registered by a package outside `issuex` is detected, given its default API
URL, held to its own limits and used for every operation it supports, with no
file of `issuex` naming it.

## Goals

1. A forge registered by a package outside `issuex` is listed, detected from
   an API URL or a remote host, given its default API URL, and built by
   `issuex.New`, shown by a test forge registered from a package of its own.
2. Detection never decides by order: a value that names two registered forges
   is ambiguous.
3. A forge's body limit, whether it takes assignees by name, and the
   operations it supports come from its registration and are applied by
   `issuex` for every forge alike.
4. `IssueRef.URL`, `ParseIssueURL` and `ParseRemote` work for every
   registered forge.
5. GitHub and GitLab are registered this way and answer as they do before
   this package.

## Non-goals

- **Webhook deliveries.** A registration has a place for the forge's webhook
  scheme; what a scheme is, and GitHub's and GitLab's, are package 05,
  `issuex_webhook_deliveries`.
- **A third real forge.** Forgejo, Gitea and Bitbucket adapters are later
  PRDs; the test forge exists only for the tests.
- **The environment step for other forges.** `issuex.ReadEnv` keeps its five
  variables, which are GitHub's and GitLab's; a variable for another forge
  comes with that forge.
- **A command-line flag value for other forges.** `cmd/issue --forge` keeps
  `github` and `gitlab`.
- **Unregistering or replacing a forge.** A registration lasts for the
  process.

## Background

After packages 02 and 03 a client is built by `issuex.New` from a `Config`,
lists are paged, and writes are exact. What still knows the two forges by
name:

- **Registry.** `RegisterAdapter(ForgeType, factory)` and the `adapters` map
  (`issuex/detect.go`), filled in `init` of `issuex/factory.go`; `New` looks
  the named forge up in it. A second registration under a name silently
  replaces the first.
- **Detection.** `forgeNamedIn` (`issuex/detect.go`) looks for `github` or
  `gitlab` in an API URL or a host; the default API URL of a host is chosen by
  a two-way switch on the forge; `isSupportedHost` (`issuex/parse.go`) gates
  `ParseRemote` and `ParseIssueURL` on the same two names.
- **Web URLs.** `IssueRef.URL` (`issuex/types.go`) and `ParseIssueURL`
  (`issuex/parse.go`) hold GitHub's and GitLab's URL shapes inline.
- **Limits and capabilities.** `GitHubMaxBodyLength` and
  `GitLabMaxBodyLength` (`issuex/bodylimit.go`) reach a client through
  `BodyLimiter`; that GitLab takes no assignees by name is code in
  `issuex/gitlab_issues.go`; nothing says which operations a forge supports.

There is no `internal/` directory yet; `deps_test.go` allows internal
packages to import this module and the standard library.

## Requirements

### Forge registry

A forge is registered once, under a lower-case name, by its adapter package.
Its registration gives `issuex` the name, how to tell from a host name or an
API URL that a host is this forge, the default API URL for a host, the body
limit, whether assignees are given by name, the operations it supports, its
web URL shapes for an issue and a pull request, how to build its client, and
its webhook scheme (package 05). The registry lists the forges in
registration order, GitHub then GitLab first.

- Registering a name twice panics at registration, naming the forge; so does
  a name that is empty or not lower-case.
- `issuex.New` builds the client of a named forge through its registration; a
  name that is not registered is `ErrUnsupportedForge`.
- GitHub and GitLab are registered this way and answer as they do today.

### Detection

- An API URL that names exactly one registered forge decides; else a remote
  host that names exactly one decides; else `ErrAmbiguousForge`. A value
  naming two forges is ambiguous, never decided by order.
- An empty API URL takes the registered default for the repository's host.
- `IssueRef.URL`, `ParseIssueURL` and `ParseRemote` work for every registered
  forge: the forge is the one whose registration recognises the host.

### Registered facts and operations

- The body limit applied before a write, and reported by `MaxBodyLength`, is
  the registered one.
- On a forge registered as not taking assignees by name they are not sent,
  and an update that sets only assignees fails before anything is sent.
- An operation the forge supports reaches its adapter; one it does not
  support fails with `ErrUnsupportedForge`, naming the forge and the
  operation, and sends nothing.

### Flows

- **A third forge appears.** A package outside `issuex` registers
  `testforge`; a server builds a client from a configuration whose API URL
  names it and no forge; detection chooses it; every operation reaches its
  test server; no file of `issuex` names it.

## Design Decisions

1. The new names are `issuex.Forge` (a registration), `issuex.Register`,
   `issuex.Forges` (the registrations in order) and `issuex.Operation` (one
   constant per `Client` operation). `RegisterAdapter` is removed.
   `ForgeType` stays as the type of a forge's name, with its GitHub and
   GitLab constants.
2. A name that is empty or holds a character outside `a` to `z`, `0` to `9`
   and `-` panics at registration like a duplicate: both are programming
   errors of the adapter package, found at start-up.
3. The shared checks move out of the adapters: `issuex` wraps the client a
   registration builds and applies the body limit, the assignee rule and the
   supported-operations rule itself, so an adapter cannot forget them.
4. Web URL shapes are part of the registration because `IssueRef.URL` and
   `ParseIssueURL` are forge rules like any other; a reference whose host is
   empty stays GitHub's, as today.
5. The test forge is `internal/testforge`: a package of its own that
   registers `testforge` in `init`, used only by tests of the external test
   package `issuex_test`. Being a real package outside `issuex` is the proof
   the goal asks for; being internal keeps it out of the public API.
6. The test forge recognises a host whose name holds `testforge`, so no real
   host is ever claimed by it and `github-testforge.example.com` is the
   ambiguous case.
7. A registration cannot be removed, so tests never register a forge whose
   rule could match a host another test uses.

## Dependencies

- `.specs/02_issuex_explicit_client` (active, no task done yet):
  `issuex.New`, `Config` and detection without the environment, which this
  package turns into detection by the registry.
- `.specs/03_issuex_paged_reads_and_writes` (active, no task done yet): the paged operations a registration's operation list names, the body
  limit check and the assignee rule this package moves behind the
  registration.

## Glossary

- **adapter**: the code of one forge behind the forge-neutral client,
  registered under the forge's name.
- **registration**: what an adapter package gives `issuex` about its forge.
- **test forge**: `testforge`, the forge `internal/testforge` registers for
  the tests.
