# Security policy

HoneyComb is a local-first workbench: a daemon (`honeycombd`) on your machine,
a CLI (`hc`), the desktop Studio client, the mobile companion and the HiveWork /
WorkBee workers it drives. Because it runs coding agents on your files and
serves a browser and phone client, we take reports about it seriously.

## Supported versions

Security fixes land on the latest released line only. Older releases and
pre-release builds are not patched; upgrade to the newest tag.

| Version | Supported |
| ------- | --------- |
| 0.2.x   | yes       |
| < 0.2   | no        |

## Reporting a vulnerability

Please do not open a public issue for a suspected vulnerability.

Use GitHub's private vulnerability reporting on the
`Security` -> `Report a vulnerability` page of this repository. It keeps the
report visible only to the maintainers until an advisory is published.

A useful report includes:

- the version or commit you tested, and the platform;
- the component (`honeycombd`, `hc`, Studio, the companion, a worker, or the
  release artifacts) and a minimal reproduction;
- what an attacker gains, and what access they need first (a local account, a
  paired phone, a malicious project, a network position);
- any logs or screenshots that do not contain your own secrets.

Never paste API keys, tokens, pairing secrets, keychain passwords or private
keys into a report; redact them.

## What is in scope

- the daemon's local socket and authenticated gateway: authentication bypass,
  missing origin or pairing checks, request handling that reaches outside the
  data directory;
- the pairing flow and device credential storage;
- the sandbox a worker gives a coding agent: escaping the assigned workspace,
  the scope path check, or the review trail;
- anything that lets a released archive, checksum, or Studio DMG be tampered
  with or misrepresented;
- a dependency that is reachable with a known vulnerability.

## What is out of scope

- an attacker who already controls your unlocked account or has full file
  access to your machine;
- the security posture of third-party agents and connectors you configure
  yourself (they run with the permissions you give them);
- findings that only work against a locally built, unreleased binary with a
  deliberately weakened configuration;
- missing hardening headers on a page the daemon serves only on loopback for
  its own client.

## What happens next

We confirm the report, agree a fix and a disclosure date with you, and credit
you in the advisory unless you prefer otherwise. Please give us a reasonable
window to ship a fix before publishing anything about the issue.
