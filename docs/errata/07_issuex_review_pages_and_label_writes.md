# Erratum: review pages and label writes of issuex (spec 07)

Spec: `.specs/07_issuex_review_pages_and_label_writes`. This file records the
changes in behaviour the package makes to the exported API of `issuex`, and
each place where the code or its tests differ from what the spec says or
assumed. The rules the code follows are in
[ADR 07](../adr/07-page-reviews-as-a-consumer-pages-them-and-read-labels-before-writing.md).

## Behaviour change (v0)

No exported identifier changes. `RemoveLabel` on GitHub fails with the
forge's not-found failure for an issue that does not exist, where it
succeeded; `EnsureLabel` sends no create for a label that exists, and
returns a GitLab label's colour without `#`; GitLab's review pages hold
different reviews at the same size.

## Where the code differs from the spec

- **Tests by behaviour, not by extension.** The checks name existing tests
  to extend. The behaviours are new table tests named for what they check,
  beside those tests; the existing tests keep their names.
- **Tests another package recorded.** Spec 03 recorded subtests of
  `TestGitHub_Label_Idempotent_TS_02_15`, `TestGitLab_CreateLabel_TS_03_17`,
  `TestCreateLabelAndPR` and `TestGitLabCreateLabelDefaultsTheColour` that
  assumed a create first. Their names are kept; the held-label subtests'
  first read now answers 404, so they exercise a create refused because the
  label exists, their colours read without `#`, and the command tests expect
  no write for a held label where they expected the create alone. `speca 03
  --verify-evidence` passes.
- **The check for any note.** When the approvals fill their page exactly,
  the GitLab adapter asks for one note (`per_page=1`) to learn whether any
  follows; the spec's check speaks of note pages of size S, which the note
  pages read after it are.
- **Documentation once.** The tasks' documentation steps were done once, from
  the finished code.
