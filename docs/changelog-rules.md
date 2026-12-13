# FancyLM release notes

- releases are tagged commits off the `main` branch
- version numbers are sequential like v1, v2, ...
- each release entry is its own file named `changelog/v<version>.md`,
  for example `changelog/v1.md`, starting with the H2 heading below
- for v1, cover the fork changes since the upstream v279 baseline
- after v1, compare `main` with the last FancyLM release tag
- read each commit's full message and its pull request description; use them
  to explain what changed, why, and what caused any fixed problem
- for each landed commit, credit the contributor with a link to their GitHub
  profile, e.g. `by [@username](https://github.com/username)`
- summary for the release by following the template example below
  - a H2 heading with the version number and date
  - a single summary line of each commit in the release
  - a placeholder for `> maintainer notes`

## Example

```
## v1 (Jan 2, 2026)

A very short one line summary of the key changes in this release.

> maintainer notes

----

- [PR #1](https://github.com/TheFancyRobot/FancyLM/pull/1) Title from PR: one line, very short summary of changes.  [@contributor](https://github.com/contributor)
- [PR #2](https://github.com/TheFancyRobot/FancyLM/pull/2) Title from PR: one line, very short summary of changes.  [@contributor](https://github.com/contributor)
- ...
```
