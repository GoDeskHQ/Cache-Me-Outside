# Upstream sync analysis — December 2026

Upstream is the open-source engine this tree is built on (BSD-3-Clause), branch `unstable`, plus
the 9.1.x / 9.2.x release notes. Checked 2026-12-22 from public PR
descriptions and release notes only (no network fetch of source into this
repository). Cache Me Outside's recorded branch point is 2026-11-23.

## Branch point does not match the code

Two upstream changes merged **before** 2026-11-23 are not in this tree:

- `bgsave-default-method` was renamed to `forkless-policy` on 2026-11-03
  (upstream PR #5261), with values `require-fork` / `prefer-forkless`.
- Part of the Path Hash command family was renamed or reshaped on
  2026-11-02/03 (#5066, #5067, #5069, #5070, #5071).

And one change merged **after** it is already here: `tls-groups` (upstream
#4502, 2026-12-07). Either the real branch point is earlier than 2026-11-02, or
these were picked separately. This should be settled before the next merge;
`git merge-base` against an upstream remote will tell (this workspace has no
remote by design).

## What this phase did (backward compatible, tested)

| Upstream | Here | Test |
| --- | --- | --- |
| `forkless-policy` (`require-fork` / `prefer-forkless`) | Accepted as an alias of `bgsave-default-method`; both value spellings accepted. `CONFIG GET` answers under the name asked; values print as `fork` / `forkless`. | `tests/unit/cmo-upstream-aliases.tcl` |
| `PHPATHEXISTS key path` | Alias of `PHEXISTS` | same |
| `PHPATHCOUNT key [PREFIX prefix]` | New; without `PREFIX` same as `PHCARD` | same |
| `PHPATHDEL key path [WITHSUBPATHS]` | New; deletes the path, or the path and every `path/…` below it; replies with paths deleted; event `phpathdel` | same |

Existing names (`PHCARD`, `PHEXISTS`, `PHDELPREFIX`, `PHLONGEST`, `PHSCAN`) are
unchanged, so current clients keep working.

## Not done here (needs a decision or a real merge)

| Upstream | Why not now |
| --- | --- |
| `PHLONGEST` removed, `PHPREFIXES … COUNT 1` / `EXCLUSIVE`, longest-first order | Changes an existing reply order; needs a compatibility decision. |
| `PHSCAN key path cursor` (per-path field scan) and `PHPATHSCAN key cursor [PREFIX] [COUNT]` | `PHSCAN` here has a different shape (path traversal); upstream reused the name. Adding `PHPATHSCAN` is safe; changing `PHSCAN` is not. |
| Forkless full sync (#4797) and the `forkless_fallbacks_*` INFO fields | A replication protocol change (RDB opcode 242, `+FULLRESYNC … -1`, `REPLCONF capa inband-repl`). Must come in as a merge with its tests, not re-implemented. |
| `aof-integrity-check` (#3565) | Changes the AOF file format (block headers, CRC chain, manifest checksum). Must be merged, not re-implemented; it also interacts with BACKUP (B5), which hard-links AOF files. |
| `tls-groups` guard | Upstream compiles it only when OpenSSL supports groups (`TLS_NO_GROUPS`). Upstream says #4502 is a port of a change from a project whose post-7.4 code is not BSD; Jonathan should check provenance before taking the upstream version. |
| Async AOF offload (#3381: `bio-aof-offload-enabled`, `aof-offload-write-timeout`) | New durability mode; merge with its tests. |
| Replication offset restored from AOF (#5425), `O_APPEND` INCR files (#5976), AOF startup hardening (#5810-#5812) | Merge. |
| Security fixes CVE-2026-125939…125947 (#5821-#5828, in 9.2.2 / 9.1.5) | **Priority**: take these in the next merge. |
| Tracking invalidation on `SWAPDB` (#5690), `BITFIELD OVERFLOW FAIL` propagation (#5611), IPv6 client filters (#5650) | Behaviour fixes; merge. |

## Recommendation

1. Add a read-only upstream remote in the build environment (not in this
   workspace), find the true merge base, and merge `unstable` up to the
   9.2.2 security fixes first.
2. Keep the aliases above after the merge (they are harmless) and drop any
   duplicated definitions the merge brings in.
3. Decide the Path Hash compatibility policy (keep old names as aliases for
   one release, then deprecate).
