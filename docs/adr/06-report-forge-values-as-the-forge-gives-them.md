# 06. Report forge values as the forge gives them

**Status:** accepted
**Date:** 2026-12-01
**Related:** [PRD 04](../prd/04-report-forge-values-faithfully-and-forge-neutrally.md),
[ADR 03](03-page-every-list-and-make-writes-exact.md),
[ADR 04](04-register-every-forge-with-its-rules.md)

## Context

After ADR 04 a server could reach every forge through `issuex`, but not trust
what it read. `issuex` filled in values the forge had not given: a merge
setting GitHub reports only to an administrator read `false`, an absent GitLab
`merge_method` read as a merge commit allowed, and GitHub's anonymous answer
without `permissions` read as no access at all. It dropped values the forge
gave: a GitLab note's `id` and `updated_at`, a renamed file. And it passed some
values on in one forge's words while translating them for the other: GitHub's
check-run statuses and conclusions as GitHub wrote them, GitLab's `locked` and
`merged` states, a GitLab job that had not started as `in_progress`. A consumer
with a fixed response contract, such as Parley's hub, had to keep forge-specific
code beside `issuex` to answer correctly.

## Decision

**Every value `issuex` returns is what the forge said, in one vocabulary for
every forge, or explicitly absent.**

- **Absent is a nil pointer.** The three merge settings of `Repository` are
  `*bool`; nil means the forge's answer did not report the setting.
  `MergePullRequest`'s default method treats nil as not allowed, so it chooses
  as before. A time the forge does not give stays the zero `time.Time`: the
  zero time is never a forge's real time, and no time field changes type.
- **One vocabulary, Parley's.** States (`open`, `closed`, `merged`), file
  statuses (`added`, `modified`, `deleted`, `renamed`), check-run statuses
  (`queued`, `in_progress`, `completed`) and conclusions (`success`,
  `failure`, `cancelled`, `skipped`, `neutral`, `""`) are fixed sets; each
  adapter maps its forge's words onto them, and a word a forge adds maps to the
  set's neutral member (`open`, `modified`, `queued`, `""`), so no value outside
  a set is ever returned. Parley's response types are the source because they
  are the only consumer contract for these values, already specified and
  tested.
- **A summary is the forge's.** `CheckRun.Summary` is GitHub's
  `output.summary` and `""` on GitLab: a text `issuex` composes is not the
  forge's summary.
- **What the forge did not say is not guessed.** A GitHub answer without
  `permissions` reports pull allowed, because the forge answered the read; a
  GitLab project of no stated visibility is private; a pull request whose head
  the forge does not give has no check runs, and no request is made for an
  empty head. GitLab's `permissions.pull` stays derived from the access level:
  a Guest on a private project cannot clone it.
- **A position holds only what a first page could have put there.** A
  check-run position passed back whose head is not a full commit id, or whose
  pipeline is not a pipeline id, is refused before anything is sent, as every
  position the read cannot use is under ADR 03.

## Consequences

- The exported API breaks in v0: the three merge settings change from `bool`
  to `*bool`. `cmd/issue`'s output keeps its schema (a pointer is described as
  its pointee, and the members were already optional) and now leaves out a
  setting that is not reported.
- `cmd/issue`'s check counts follow the vocabulary: a GitLab job that has not
  started counts as `queued`.
- A consumer maps `issuex`'s values to its own types without decoding a forge's
  answer; the forge-specific code Parley's hub keeps for these values can go.
