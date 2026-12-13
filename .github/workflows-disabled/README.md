# Disabled workflows

Nothing in this folder runs. Workflows only run from .github/workflows.

upstream-sync.yml and sync-upstream.sh open a pull request that merges the upstream
engine into this repository. They are parked here because the repository builds and
tests on GitGoat CI only. To use them, set CMO_UPSTREAM_URL for the job, move
upstream-sync.yml back into .github/workflows, and review the merge by hand.
Never let the job push to unstable or main.
