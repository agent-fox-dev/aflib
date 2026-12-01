# 07. Page reviews as a consumer pages them, and read labels before writing

**Status:** accepted
**Date:** 2026-12-01
**Related:** [PRD 04](../prd/04-report-forge-values-faithfully-and-forge-neutrally.md),
[ADR 03](03-page-every-list-and-make-writes-exact.md),
[ADR 06](06-report-forge-values-as-the-forge-gives-them.md)

## Context

ADR 06 made the values `issuex` returns the forge's, in one vocabulary. Its
pages and label writes still answered differently from what a consumer
expects. A GitLab list stopped where GitLab named its next page only in a
`Link` header, as its keyset pagination does. GitLab's review listing ended
the approvals on a page of their own and named a next page after approvals
that filled theirs even when the merge request had no note, so every caller
paid a request for an empty page. GitHub's unsubmitted (`pending`) reviews
were passed on. Removing a label from a GitHub issue that does not exist
succeeded, because GitHub answers 404 for both "no such label on the issue"
and "no such issue". Ensuring a label posted a create first, so a credential
that may read labels but not create them could not ensure one that exists,
and an existing label cost a refused create and a read.

## Decision

- **A GitLab page continues where GitLab says so.** `gitlabHasNextPage` reads
  `Link` with `rel="next"` as GitHub's adapter does, or a non-empty
  `X-Next-Page`; a page with no entry still names no next page (ADR 03).
- **A review page is a consumer's page.** On GitLab the approvals come first,
  `Size` to a page, and the page where they end is filled with notes from note
  pages of the places left (L); the notes continue in pages of L, so no page
  holds more than `Size`. When the approvals fill their page exactly, one
  request for a single note tells whether any follows, and a next page is
  named only then; the notes continue in pages of `Size`. The position carries
  the approvals listed, or `notes:<L>`; anything else is `ErrInvalidRequest`.
- **Only submitted reviews, in four states.** A review is `approved`,
  `changes_requested`, `commented` or `dismissed`; GitHub's `pending` reviews,
  and any state outside the four, are left out once the page is read, the next
  page named from the forge's answer as sent.
- **A label write says what the forge says.** GitHub's `RemoveLabel` reads the
  issue after a 404 to tell the two apart: no label on an existing issue is
  success, no issue is the read's not-found failure. `EnsureLabel` reads
  before it creates, on both forges, through one `ensureLabel`; a create
  refused because the label appeared meanwhile reads it again. A returned
  label's colour has GitLab's `#` removed and is lower-cased.

## Consequences

- A consumer's page (`limit`, `next_cursor`) is one `issuex` page, and no
  caller reads a page that holds nothing but what the forge's notes leave out.
- Ensuring an existing label costs one request and needs no create
  permission; ensuring a new one costs a read more than before.
- Removing a label from a GitHub issue that does not exist now fails with
  `IsNotFound`, where it succeeded.
