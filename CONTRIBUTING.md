# Contributing to Cache Me Outside

Thanks for helping. This repository is developed on GitGoat and mirrored to GitHub; changes land through pull requests.

## Workflow

1. Branch from `unstable`. Never push directly to `unstable`.
2. Keep each pull request focused. Separate refactors from behavior changes.
3. Add or update tests with the change: Tcl integration tests under `tests/`, C unit tests under `src/unit/`, and the Python, Go, and Node tests next to the tools they cover.
4. Run the smallest relevant test scope first, then the full CI. CI must be green before merge.
5. The pull request description needs a "Product tie:" line saying which plan row or product requirement it serves.
6. Docs change with behavior. If a command, config, or deploy flag changes, update `docs/cache-me-outside/`.

## Code style

See [DEVELOPMENT_GUIDE.md](DEVELOPMENT_GUIDE.md). C and C++ files follow the repository `.clang-format`.

## Security

Do not open public issues for vulnerabilities. See [SECURITY.md](SECURITY.md).

## Conduct

Participation is governed by [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).

## Licensing of contributions

Contributions are accepted under the license of the files they modify. Keep existing copyright and license headers intact.
