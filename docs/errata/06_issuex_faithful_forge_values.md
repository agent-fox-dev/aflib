# Erratum: faithful forge values of issuex (spec 06)

Spec: `.specs/06_issuex_faithful_forge_values`. This file records the breaking
change the package makes to the exported API of `issuex`, and each place where
the code or its tests differ from what the spec says or assumed. The rules the
code follows are in
[ADR 06](../adr/06-report-forge-values-as-the-forge-gives-them.md).

## Breaking change (v0)

- `Repository.AllowMergeCommit`, `AllowSquashMerge` and `AllowRebaseMerge`
  change from `bool` to `*bool`; nil means the forge did not report the
  setting. A caller that read them as `bool` dereferences them, treating nil as
  it treated `false`.

Nothing is added or removed.

## Where the code differs from the spec

- **Tests by behaviour, not by extension.** The checks name existing tests to
  extend (`TestGitHub_GetRepository_TS_02_5` and others). The behaviours are
  new table tests named for what they check, beside those tests, as the
  steering file asks; the existing tests keep their names and only the
  assertions this change contradicts were updated (a renamed file, a GitLab
  job's summary, merge settings read through `*bool`).
- **Short heads in test fixtures.** Two existing fixtures gave a pull request
  a head that is not a full commit id (`aaa` in
  `TestGitHub_PR_CI_Reviews_Comment_TS_02_19` and in `sideRead` of
  `issuex/pagination_test.go`); a position carrying it is now refused, so they
  give full commit ids.
- **The command's project URL in its end-to-end test.** The spec's smoke check
  runs `issue https://gitlab.com/g/s/p` against the test forge. With a host,
  `issuex.Env` applies `GITLAB_API_URL` only to the host that URL names, so a
  `gitlab.com` URL is read from gitlab.com; the test passes the fake forge's
  own URL as the project's URL.
- **Documentation once.** The tasks' steps update `docs/` and run `make doc` in
  each task; the documentation was written once, from the finished code.
