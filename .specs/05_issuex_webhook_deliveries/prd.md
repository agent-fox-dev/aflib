---
spec_id: "05"
spec_name: "issuex_webhook_deliveries"
title: "Recognise, verify and reduce a forge's webhook deliveries in its adapter"
status: "active"
created_at: "2026-11-30T17:31:33Z"
intent_hash: "85704cad404855d3f1fa13567d68b8e6cd8b05040e179627ecd120826f447c82"
contract_hash:
  requirements.json: "e13f047c6c670546926e2a1b22a54d68ed91f64d2f94b275d076d2acedaf5507"
  tasks.json: "de62cb4647d2e3f9f1c120436ee64fa643257dbf8260ea8abc9aea5d6eb2659c"
schema_version: 3
source: "docs/prd/03-make-issuex-embeddable-in-a-server.md"
---

# Recognise, verify and reduce a forge's webhook deliveries in its adapter

## Intent

A server that relays what happens on a forge has to know how each forge signs
a webhook delivery and what its payload means, and today it carries that
knowledge itself, forge by forge, so a forge added to `issuex` is still
missing from the server. This package puts a forge's webhook scheme in the
forge's adapter: given a delivery's headers, body and secret, the adapter
says whether the delivery is its own, verifies it, names it, and reduces its
body to forge-neutral events, so that a forge registered with `issuex` is
complete for every consumer, deliveries included.

## Goals

1. A forge's adapter says from a delivery's headers whether the delivery is
   in its scheme, and whether its scheme authenticates by headers alone.
2. Given the headers, the body and the secret, the adapter verifies the
   delivery, comparing in constant time, and gives its id and event name; a
   delivery that does not verify fails the same way whatever the cause.
3. Reducing a body gives the repository path, the sender's login and a
   possibly empty list of forge-neutral `issue`, `comment`, `pull_request`
   and `push` events, by the mapping of Parley PRD §12's FRG-FR-040.
4. A forge registered by a package outside `issuex` has its deliveries
   recognised, verified and reduced through the same calls, shown by the
   test forge.

## Non-goals

- **Registering webhooks on a forge.** `issuex` verifies and reads
  deliveries; creating, changing or deleting a forge's webhook is not its
  job.
- **Storing or deduplicating deliveries, or naming a consumer's events.**
  The delivery log, the duplicate answer and the `parley.forge.*` names stay
  in the consumer.
- **Comparing the repository with the one a consumer expects.** Reduction
  gives the path; whether it is the right repository is the consumer's rule.
- **Size cuts on event fields.** Cutting a title, a label or the number of
  label events is the consumer's event-size policy.
- **An HTTP handler.** `issuex` takes headers and a body; reading the
  request, limiting its size and answering it are the server's.
- **Deliveries in `cmd/issue`.** The command does not change.

## Background

After package 04 a forge is an `issuex.Forge` registered with
`issuex.Register`, with a place for its webhook scheme that no forge fills.
`issuex` knows nothing of webhooks. Parley verifies and reduces GitHub and
GitLab deliveries itself (`parley/internal/forge/ingress.go`,
`github_hook.go`, `gitlab_hook.go`, `reduce.go`; Parley PRD §12, FRG-FR-036
to FRG-FR-040), and that specification is the source of the rules here.

The test forge of package 04, `internal/testforge`, registers `testforge`
from a package outside `issuex` and is used by the external test package
`issuex_test`.

## Requirements

### Recognition

A forge's adapter, given a delivery's headers, says whether the delivery is
in its scheme: GitHub's when `X-Hub-Signature-256` is present, GitLab's when
`X-Gitlab-Token` is present. It also says whether its scheme authenticates by
headers alone, so a server can refuse before reading the body: GitLab's does,
GitHub's does not. `issuex` finds the forge of a delivery by asking the
registered forges in registration order.

### Verification

Given the headers, the body and the secret, the adapter verifies the
delivery, comparing in constant time:

- GitHub: `X-Hub-Signature-256` appears exactly once and equals `sha256=`
  followed by the lower-case hex HMAC-SHA256 of the raw body under the secret.
- GitLab: `X-Gitlab-Token` appears exactly once and equals the secret.

A delivery that does not verify fails with `ErrDeliveryUnverified`, with one
message for every cause and nothing of the secret or the signature in it. An
empty secret verifies nothing.

A verified delivery gives its id (GitHub `X-GitHub-Delivery`; GitLab
`Idempotency-Key`, else `X-Gitlab-Event-UUID`) and its event name
(`X-GitHub-Event`, `X-Gitlab-Event`). A missing id, an id that is not 1 to 255
printable ASCII characters, or a missing event name is a failure saying
which.

### Reduction

Reducing the body gives the repository path (GitHub `repository.full_name`,
GitLab `project.path_with_namespace`) or none, the sender's login (GitHub
`sender.login`, GitLab `user.username`, or `user_username` in a push body), and a possibly empty list of
forge-neutral events:

- `issue` `opened`, `edited`, `closed`, `reopened`, `labeled`, `unlabeled`:
  number, web URL, title, label names, and the label of a label action;
- `comment` `created`: the number, the comment's web URL, whether it is on a
  pull request;
- `pull_request` `opened`, `reopened`, `synchronize`, `closed`, `merged`:
  number, web URL, head and base branch;
- `push`: the ref and the revisions before and after.

The mapping, anything not listed reducing to no events:

| Forge | Event and action | Events | Required |
|---|---|---|---|
| GitHub | `issues`: `opened`, `edited`, `closed`, `reopened` | `issue` with that action | `issue.number` |
| GitHub | `issues`: `labeled`, `unlabeled` | `issue` with that action | `issue.number`, `label.name` |
| GitHub | `issue_comment`: `created` | `comment` `created` | `issue.number` |
| GitHub | `pull_request`: `opened`, `reopened`, `synchronize` | `pull_request` with that action | `pull_request.number` |
| GitHub | `pull_request`: `closed` | `merged` when `pull_request.merged` is true, else `closed` | `pull_request.number` |
| GitHub | `push` | `push` | `ref` |
| GitLab | `Issue Hook`: `open`, `close`, `reopen` | `issue` `opened`, `closed`, `reopened` | `object_attributes.iid` |
| GitLab | `Issue Hook`: `update` | `edited` when the title or description changed; then one `unlabeled` per removed label and one `labeled` per added label, each group in name order | `object_attributes.iid` |
| GitLab | `Note Hook` on an issue or a merge request | `comment` `created` | the `iid` of the issue or merge request |
| GitLab | `Merge Request Hook`: `open`, `close`, `reopen`, `merge` | `pull_request` `opened`, `closed`, `reopened`, `merged` | `object_attributes.iid` |
| GitLab | `Merge Request Hook`: `update` | `synchronize` when new commits were pushed (`oldrev` present), else none | `object_attributes.iid` |
| GitLab | `Push Hook`, `Tag Push Hook` | `push` | `ref` |

A body that is not one JSON object, or lacks a field the mapping requires or
has it with the wrong type, is malformed and names the field; an event or
action without a mapping reduces to no events, which is not an error.

### Flows

- **A server verifies a delivery.** A server finds the GitHub adapter
  recognises a delivery's headers, verifies it against the secret, reads its
  id and event name, and reduces an `issues` `labeled` body to one `issue`
  `labeled` event with the repository path and sender.
- **A third forge's deliveries.** The test forge registers a scheme of its
  own; its deliveries are recognised, verified and reduced through the same
  calls; no file of `issuex` names it.

## Design Decisions

1. Webhook verification and reduction live in the forge's adapter (the
   user's decision), so a forge added here is complete for every consumer.
2. The neutral event vocabulary is Parley's FRG-FR-040 set: the only
   consumer relaying deliveries, with a mapping already specified and tested.
3. Size cuts on event fields (title 256 bytes, label 1,024 bytes, 100 label
   events) stay with the consumer: they are its event-size policy, not the
   forge's.
4. The new names are `issuex.WebhookScheme` (what a registration's `Webhook`
   holds: `Recognises`, `HeaderOnly`, `Verify`, `Reduce`),
   `issuex.DeliveryForge` (the registered forge of a delivery's headers),
   `issuex.Delivery` (id and event name), `issuex.Reduction` (repository,
   sender, events), `issuex.Event`, the sentinels `ErrDeliveryUnverified`,
   `ErrDeliveryIdentity` and `ErrDeliveryMalformed`, and
   `*issuex.DeliveryError`, which names the field.
5. `DeliveryForge` asks the forges in registration order and answers the
   first that recognises the headers, so a request carrying both GitHub's
   and GitLab's header is GitHub's, as in Parley's FRG-FR-036. Unlike
   detection of a client's forge, nothing is sent anywhere on this answer,
   and the delivery still has to verify.
6. Verification comes before identity: a delivery that does not verify
   fails as unverified even when its id or event name is also missing, so an
   unauthenticated sender learns nothing about what else was wrong.
7. An empty secret verifies nothing, for every forge: a consumer that has no
   secret for a repository must not accept its deliveries, and an HMAC under
   an empty key is one anyone can compute.
8. Printable ASCII for a delivery id is the space to the tilde (0x20 to
   0x7E).
9. A field the mapping does not require (a title, a URL, a branch) that is
   absent leaves its event field empty; only the required fields make a
   body malformed.
10. The field a malformed body names is the dotted path of the mapping's
    table (`issue.number`), and `body` when the body is not one JSON object.
11. GitLab's sender login is `user.username` (`user_username` in a push
    body, which has no `user` object), and its label names are the
    `title` of each label: the payload's own names for what GitHub calls
    `login` and `name`.

## Dependencies

- `.specs/04_issuex_forge_registry` (active, no task done yet): the
  registration whose webhook scheme this package defines and fills for
  GitHub, GitLab and the test forge (its handoff H-1).
- Parley PRD §12 (`parley/docs/prd/12_forge.md`), FRG-FR-036 to FRG-FR-040:
  the source of the verification rules and the mapping adopted here.

## Verified External API

Read in the Go 1.27 standard library: `crypto/hmac.New`, `crypto/hmac.Equal`,
`crypto/subtle.ConstantTimeCompare`. The field names of GitHub's and GitLab's
webhook payloads are **unverified** here: they are the ones Parley's mapping
names, and are to be confirmed against the forges' documentation.

## Glossary

- **delivery**: one webhook request a forge sends.
- **scheme**: how one forge marks, signs and names its deliveries.
- **reduction**: turning a delivery's body into forge-neutral events.
- **adapter**: the code of one forge behind the forge-neutral client,
  registered under the forge's name.
