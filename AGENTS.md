# AGENTS.md

## Change files

Each change that users of Owlee can see gets a file in `.changes/`, in the same commit as the change. The files become
`CHANGELOG.md` and the release notes (see [`RELEASE.md`](RELEASE.md)). Write a file with `scripts/change.sh`:

```bash
scripts/change.sh --type fixed --summary 'Lost the replay of an error event when the replay was still uploading' --detail 'The event links the replay when the last segment arrives'
scripts/change.sh --type changed --breaking --summary 'Required `OWLEE_PUBLIC_ORIGIN` at startup'
scripts/change.sh --notes   # the entries of the next release
```

- One file per change. When a commit changes something that an unreleased change file describes, edit that file.
- Tests, documentation, refactors, and CI, scripts or release tooling that users do not see need no file. Use
  `maintenance` only for a change that matters to people who build, host or release Owlee.
- Types: `added`, `changed`, `deprecated`, `removed` (next release: minor); `fixed` (a bug users can see), `security`,
  `maintenance` (next release: patch). Add `--breaking` when users must act after the upgrade (next release: minor
  before 1.0, major after).
- The summary reads as one sentence after its section heading, never as an imperative commit subject: `Added` /
  `Changed` / `Deprecated` / `Removed` + what it acts on (`Source map uploads from sentry-cli`); `Fixed` + the bug, not
  the fix (`Lost the replay of an error event when the replay was still uploading`). `Security`, `Maintenance` and
  breaking changes start with a verb in the past tense. A `--detail` says how it works now, in the present tense.
- Start with a capital letter or a code span and end without a period. Name the page, setting or API field, not the
  file. Put UI names and settings in code spans, no bold. Link fixed issues at the end of the summary. No exploit
  details.

## Releases

[`RELEASE.md`](RELEASE.md) is the source of truth for releases. Read it before you do a release, and before you change
`scripts/release.sh`, `scripts/undo-release.sh`, `scripts/version.sh`, `scripts/sync-cdn.sh` or
`.github/workflows/release.yml`.
