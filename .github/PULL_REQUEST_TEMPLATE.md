## What this changes

<!-- One or two sentences on the problem and how this fixes it. -->

## Why

<!-- The bug, gap or request behind the change. Link the issue when there is one. -->

## How it was verified

<!-- The commands you ran and what they printed, not just "tests pass". -->

- [ ] `bash scripts/check.sh`
- [ ] `bash scripts/test.sh`
- [ ] `bash scripts/verify.sh`
- [ ] `bash scripts/vulncheck.sh` (when a dependency, module or release path changed)

## Checklist

- [ ] The change stays inside its intended scope; unrelated files are untouched.
- [ ] Go code stays pure Go with `CGO_ENABLED=0`; no new cgo dependency.
- [ ] No new `//nolint`, `t.Skip`, `@ts-ignore` or `eslint-disable` bypasses.
- [ ] No secret, token, private key, credential or local database is committed.
- [ ] `CHANGELOG.md` has an entry when a user-visible behaviour changed.
- [ ] Release-facing changes (`.goreleaser.yaml`, packaging scripts, workflows)
      were exercised with `scripts/release-snapshot.sh`, `scripts/release-smoke.sh`
      or the packaging script's `--dry-run`.
