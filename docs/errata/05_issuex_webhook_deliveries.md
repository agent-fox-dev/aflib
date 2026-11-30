# Erratum: webhook deliveries of issuex (spec 05)

Spec: `.specs/05_issuex_webhook_deliveries`. This file records what the
package adds to the exported API of `issuex`, and each place where the code
differs from what the spec says or assumed. The rules the code follows are in
[ADR 05](../adr/05-verify-and-reduce-webhook-deliveries-in-the-adapter.md).

## API change (v0, additive)

`Forge.Webhook` keeps its type, `*WebhookScheme`. `WebhookScheme`, an empty
struct after spec 04, gains fields and the methods `Recognises`,
`HeaderOnly`, `Verify` and `Reduce`. Added: `DeliveryForge`, `Delivery`,
`Reduction`, `Event`, `EventKind` with `EventIssue`, `EventComment`,
`EventPullRequest` and `EventPush`, `DeliveryError`, and the sentinels
`ErrDeliveryUnverified`, `ErrDeliveryIdentity` and `ErrDeliveryMalformed`.
Nothing is removed or changed.

## Where the code differs from the spec

- **The scheme has exported fields the spec does not name.** The spec lists
  `WebhookScheme` with its four methods. A forge registered by another
  package has to give its scheme, and Go does not let a field and a method
  share a name, so the forge gives what differs in the fields `Header`,
  `ByHeader`, `Authenticates`, `IDHeaders`, `EventHeader`, `RepositoryField`,
  `SenderFields` and `Events`. The methods apply the shared rules on them
  (`issuex/webhook.go`). `EventKind` and its four constants type
  `Event.Kind`, whose values are the spec's (`issue`, `comment`,
  `pull_request`, `push`).
- **Some GitHub payload fields are not in the events page.** The spec asks
  for the payload field names to be confirmed against the forges'
  documentation. GitLab's webhook events page confirms every field and header
  the mapping reads, except `changes.title` and `changes.description`, which
  its example (a label change) does not show. GitHub's events page confirms
  the headers, the signature's test vector, the actions,
  `pull_request.number`, `ref`, `before`, `after`, `repository.full_name` and
  `sender.login`. `issue.html_url`, `issue.title`, `issue.labels[].name`,
  `issue.pull_request`, `label.name`, `comment.html_url` and
  `pull_request.html_url`, `merged`, `head.ref` and `base.ref` belong to the
  REST issue, label, comment and pull request objects that the payload
  embeds, which the events page does not list. The code reads them by the
  names the spec gives.
- **`Confidential Issue Hook` reduces to no events.** The spec maps it to
  none. GitLab's documentation does not list it as a value of
  `X-Gitlab-Event`; it is kept as an unmapped event name.
- **A GitLab note is mapped whatever its action.** The spec maps a `Note Hook`
  on an issue or a merge request to `comment` `created` without reading
  `object_attributes.action`, which GitLab now sends (`create`, `update`).
  The code follows the spec (`gitlabEvents` in `issuex/gitlab_webhook.go`):
  an edited note is also a `created` comment, where GitHub's
  `issue_comment` `edited` is none.
- **The documentation is written once, after the tasks.** Task 3's steps
  write the ADR, `docs/api.md`, `docs/architecture.md` and `README.md`. ADR 05
  was written with task 1, which made its decisions, and the reference
  documents in one `docs:` commit after the integration task, from the
  finished code.
