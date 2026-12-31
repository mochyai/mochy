**English** · [简体中文](CONTRIBUTING.zh-CN.md)

# Contributing to Mochy

## Getting Started

Read the [Backend & Repository Guide](AGENTS.md) (Chinese) first, and also read the [Frontend Guide](web/AGENTS.md) (Chinese) when changing `web/`. Section 5 of each guide lists the relevant reference docs by task. For changes that affect user-visible behavior or workflows, confirm the plan with the maintainers first.

Create a branch and an isolated git worktree from the latest `main` (assuming the remote is named `origin`). Pre-commit hygiene checks require `gitleaks`.

```sh
git fetch origin main
git worktree add -b my-change ../mochy-change origin/main
cd ../mochy-change
git config core.hooksPath .githooks
```

## Verifying Changes

Check Section 8 of the [Verification Guide](docs/verification.md) (Chinese) for the checks required by your change, and run every locally runnable check against your final candidate before pushing.

- Backend main module: run `make verify`. PostgreSQL tests are skipped unless `TEST_DATABASE_DSN` is set.
- Frontend: run `bun install --frozen-lockfile` in `web/` and follow Section 2 of the [Frontend Verification Guide](web/docs/verification.md) (Chinese). Vitest runs in an isolated environment.

## Submitting a Pull Request

Write commit messages in English using `type(scope): summary`. Push only to your feature branch. Confirm with a maintainer before opening a pull request targeting `main`, and describe the problem solved, what changed, and which checks were run with their results.

Mochy is licensed under [Apache-2.0](LICENSE) with attributions in [NOTICE](NOTICE). Per Section 4.2 of [Key Decisions](docs/decisions.md) (Chinese), contributors do not need to sign a CLA.
