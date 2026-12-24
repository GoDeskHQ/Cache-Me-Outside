# Upstream sync

Cache Me Outside is built on an open-source in-memory engine under the BSD-3-Clause license. The engine's copyright notices and license texts stay in the repository (LICENSE, COPYING, NOTICE, REUSE.toml, LICENSES/ and the source headers) and must not be removed.

We merge upstream changes with a normal merge commit on a branch and open a pull request. We never rewrite history and never push straight to unstable or main.

The automation is parked in .github/workflows-disabled/ (see the README there). It is not active: the repository builds and tests on GitGoat CI only. When it is turned on it:

1. Fetches the upstream engine's unstable branch from CMO_UPSTREAM_URL.
2. Creates upstream-sync/YYYYMMDD from our unstable, or checks out the branch of an open pull request labeled upstream-sync.
3. Merges upstream with a normal merge commit.
4. Pushes that branch with a regular git push (no force).
5. Opens a pull request into unstable if one is not already open.

If our unstable is already even with upstream, nothing is opened. If the merge conflicts, resolve the conflicts on that branch and push again. Do not discard the Cache Me Outside files (src/cmo_version.h, the cmo_version lines in src/server.c, deploy/, docs/cache-me-outside/, NOTICE and the CI workflows).

After a sync pull request is opened, the workflow that has to stay green is CMO CI (.github/workflows/cmo-ci.yml). It guards branding, validates Compose and Helm, runs the Python helper tests, builds the server with -Werror, and runs the Tcl subset, every Cache Me Outside engine and module Tcl suite, the engine unit tests (gtest), the Go tests and the image smoke test.
