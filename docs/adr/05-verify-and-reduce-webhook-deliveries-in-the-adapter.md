# 05. Verify and reduce webhook deliveries in the adapter

**Status:** accepted
**Date:** 2026-11-30
**Related:** [PRD 03](../prd/03-make-issuex-embeddable-in-a-server.md),
[ADR 04](04-register-every-forge-with-its-rules.md)

## Context

ADR 04 gave every registration a place for its webhook scheme and left it
empty. A server that relays what happens on a forge therefore carried each
forge's webhook knowledge itself: which header marks a delivery, how it is
signed, where its id and event name are, and what its payload means. A forge
added to `issuex` was complete for the client but still missing from the
server's ingress.

## Decision

**The scheme is part of the registration.** `Forge.Webhook` holds an
`*issuex.WebhookScheme`: a struct whose fields give what differs between
forges, and whose methods apply the rules every forge shares, so a forge
registered by another package (the test forge) gets the same rules without
repeating them. ADR 04's rule holds: issuex applies the shared rules itself
and the forge supplies only what differs.

- **Fields.** `Header` marks a delivery as the forge's and carries what
  authenticates it; `ByHeader` says whether that header alone authenticates
  it; `Authenticates(value, body, secret)` compares the header's value with
  the expected one in constant time; `IDHeaders` carry the delivery's id, in
  order of preference; `EventHeader` carries the event name;
  `RepositoryField` and `SenderFields` are dotted paths in a body; `Events`
  reduces a body, already known to be one JSON object, to events.
- **Methods.** `Recognises(h)`, `HeaderOnly()`, `Verify(h, body, secret)`
  and `Reduce(event, body)`. A nil scheme recognises nothing and verifies
  nothing.
- **Forges.** GitHub: `X-Hub-Signature-256`, `sha256=` and the lower-case hex
  HMAC-SHA256 of the raw body under the secret, compared with `hmac.Equal`,
  not header-only; id `X-GitHub-Delivery`, event `X-GitHub-Event`. GitLab:
  `X-Gitlab-Token` equal to the secret, compared with
  `subtle.ConstantTimeCompare`, header-only; id `Idempotency-Key`, else
  `X-Gitlab-Event-UUID`, event `X-Gitlab-Event`. The test forge:
  `X-Testforge-Token` compared like GitLab's, id `X-Testforge-Delivery`,
  event `X-Testforge-Event`.

**Header names match in any letter case.** A header is read under every key
of the `http.Header` that equals its name ignoring case, so headers built
without canonical keys are read too. A header is present when it has at least
one value.

**`DeliveryForge` decides by registration order.** `issuex.DeliveryForge(h)`
answers the first registered forge whose scheme recognises the headers, so
headers carrying both GitHub's and GitLab's header are GitHub's; a forge
registered without a scheme is passed over, and none gives the zero `Forge`
and false. Unlike detection of a client's forge (ADR 04), order may decide
here: nothing is sent on the answer, and the delivery still has to verify.
The schemes run outside the registry's lock.

**Verification comes before identity.** `Verify` refuses, in this order:

1. An empty secret: it verifies nothing, for every forge, since a consumer
   without a secret must not accept deliveries and an HMAC under an empty key
   is one anyone can compute.
2. The scheme's header absent or given more than once.
3. A value that does not authenticate the body under the secret.

Each of these is `ErrDeliveryUnverified` itself, one message for every cause,
holding neither the secret nor a header's value, so a sender that cannot
authenticate learns nothing about what else was wrong. Only a verified
delivery has its identity checked: the id is the first value of the first
`IDHeaders` header present and must be 1 to 255 bytes from the space to the
tilde (0x20 to 0x7E), else a `*DeliveryError` of `ErrDeliveryIdentity` with
`Field` `id`; then the event name must be present and non-empty, else `Field`
`event`. Every refusal gives the zero `Delivery`.

**Reduction is shared, the mapping is the forge's.** `Reduce` reads
every body through one decoder before the forge's mapping sees it: anything
but one JSON object (`null`, an array, a decode error or trailing data) is
a `*DeliveryError` of `ErrDeliveryMalformed` with `Field` `body`, whatever
the event name. The repository is the string at
`RepositoryField` and the sender the first string among `SenderFields`;
absent or of another type, each is empty, never an error. The forge's
`Events` then maps the body to forge-neutral events (`issue`, `comment`,
`pull_request`, `push`); a required field that is missing or of another type
is a `*DeliveryError` of `ErrDeliveryMalformed` naming its dotted path
(`issue.number`), and every error gives the zero `Reduction`. An optional
field (a title, a URL, a branch, labels) that is absent or of another type
leaves its event field empty.

**Copies.** `Register` keeps its own copy of the scheme; `Forges` and
`DeliveryForge` hand out copies, so changing a returned scheme changes no
registration.

**What stays with the consumer.** Registering webhooks on a forge, reading
the HTTP request and limiting its size, storing and deduplicating deliveries,
naming the consumer's events, comparing the repository with the one it
expects, and cutting event fields to its size policy (title, label, number of
label events) are the consumer's. `issuex` cuts no text and drops no event.

## Consequences

- A forge registered with a scheme is complete for a server's ingress: the
  server asks `DeliveryForge`, then the forge's `Verify` and `Reduce`, with no
  forge named in its code.
- A server can refuse a header-only forge's delivery before reading its body,
  by `HeaderOnly` and `Verify` with a nil body.
- A forge registered by another package without a scheme receives no
  deliveries; one whose `Authenticates` is nil verifies none.
- The API grows within v0: `WebhookScheme` gains its fields and methods, and
  `DeliveryForge`, `Delivery`, `Reduction`, `Event`, `EventKind` with its
  constants, `DeliveryError` and the three `ErrDelivery*` sentinels are added.
