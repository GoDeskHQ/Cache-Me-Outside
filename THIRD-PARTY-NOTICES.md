# Third-party notices

Cache-Me-Outside includes or is built with the third-party components below.
Each keeps its own license; full license texts are in `LICENSES/`, in the
component's own directory, or in the component's source at the version listed.
The engine fork itself is covered by `COPYING` and `NOTICE`; which paths are
GoDesk code and which are inherited is recorded in `REUSE.toml`.

Entries marked **to verify** were not confirmed from a license file or package
metadata when this list was written. They must be checked before a release
that ships them.

How this list was made: engine entries come from `REUSE.toml` and the files in
`deps/`; Go entries from the `LICENSE` file of each module that `go list -deps`
reports for `cmd/cmod`, `cmd/cmo` and `cmd/cmo-agent`; npm entries from the
`license` field of the non-dev packages in `web/package-lock.json` and
`desktop/package-lock.json`; module-image entries from each module's `LICENSE`
at the tag pinned in `Dockerfile.modules`.

<!-- The notices quoted below belong to the listed components, not to this file. -->
<!-- REUSE-IgnoreStart -->

## 1. Server engine (`valkey-server`, `valkey-cli`, `valkey-benchmark`)

Vendored under `deps/` and compiled into the binaries:

| Component | Path | License |
|---|---|---|
| libvalkey | `deps/libvalkey/` | BSD-3-Clause |
| jemalloc | `deps/jemalloc/` | BSD-2-Clause |
| linenoise | `deps/linenoise/` | BSD-2-Clause |
| LZ4 | `deps/lz4/` | BSD-2-Clause |
| xxHash | `deps/xxhash/` | BSD-2-Clause |
| HdrHistogram_c | `deps/hdr_histogram/` | CC0-1.0 AND BSD-2-Clause |
| Lua 5.1 (with lua-cjson, lua-cmsgpack, lua-struct, lua-bit) | `deps/lua/` | MIT |
| fast_float | `deps/fast_float/` | MIT |
| fpconv | `deps/fpconv/` | BSL-1.0 |
| gtest-parallel (test tool only, not in binaries) | `deps/gtest-parallel/` | Apache-2.0 |

Single files in `src/` under their own licenses (see `REUSE.toml`):
`setproctitle.c` (MIT), `crc64.[ch]` (BSD-3-Clause), `sha1.[ch]` and
`sha256.[ch]` (CC0-1.0), `siphash.c` (CC0-1.0), `mt19937-64.[ch]`
(BSD-3-Clause), `crcspeed.[ch]` and `crccombine.[ch]` (Zlib), `strl.c` (ISC),
`pqsort.[ch]` (BSD-3-Clause), `lzf*.[ch]` (BSD-2-Clause).

Linked from the operating system:

| Component | When | License |
|---|---|---|
| OpenSSL 3 (`libssl3` in the Debian 12 runtime image) | `BUILD_TLS=yes`, used by `Dockerfile` | Apache-2.0 (OpenSSL 3.x); exact package version per image — **to verify** per release |
| Zstandard | only with `BUILD_ZSTD=yes` (not used by the images) | **to verify** if enabled |

The in-tree modules `modules/timeseries`, `modules/array`,
`modules/probabilistic` and `modules/vectorset` are GoDesk code
(BSD-3-Clause) and have no third-party dependencies beyond libc/libm.

## 2. Modules image (`Dockerfile.modules`)

| Component | Version (tag) | License | Source of the finding |
|---|---|---|---|
| valkey-json (`libjson.so`) | 1.0.3 | BSD-3-Clause, "Copyright (c) 2024, Valkey" | `LICENSE` at tag 1.0.3 |
| valkey-bloom (`libbloom.so`) | 1.0.1 | BSD-3-Clause, "Copyright (c) 2024-present, Valkey contributors" | `LICENSE` at tag 1.0.1 |
| valkey-search (`libsearch.so`) | 1.3.0 | BSD-3-Clause, "Copyright (c) 2024-present, valkey-search contributors" | `LICENSE` at tag 1.3.0 |
| valkey-search bundled sources: `hdrhistogram_c`, `hnswlib`, `icu`, `simsimd`, `snowball` (its `third_party/` at 1.3.0) | as pinned by valkey-search 1.3.0 | **to verify** | directory listing only |
| gRPC, Protobuf, Abseil (compiled from source by the valkey-search build) | as pinned by valkey-search 1.3.0 | **to verify** | — |
| Rust crates linked into `libbloom.so` (from its `Cargo.lock`) | as pinned by valkey-bloom 1.0.1 | **to verify** | — |
| Prebuilt `libsearch.so` used by CI (`SEARCH_FROM` image) | — | provenance **to verify** (see A4 G-18) | — |
| Debian 12 (bookworm-slim) base packages | image build date | per-package; copyright files are in `/usr/share/doc/*/copyright` inside the image | — |

## 3. Go programs (`cmod`, `cmo`, `cmo-agent`)

Go standard library: BSD-3-Clause (The Go Authors). Modules linked into the
three programs (versions from `go.mod`):

| Module | Version | License |
|---|---|---|
| github.com/dustin/go-humanize | v1.1.0 | MIT |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause |
| github.com/jackc/pgpassfile | v1.0.0 | MIT |
| github.com/jackc/pgservicefile | v0.0.0-20240606120523-5a60cdf6a761 | MIT |
| github.com/jackc/pgx/v5 | v5.13.0 | MIT |
| github.com/jackc/puddle/v2 | v2.2.3 | MIT |
| github.com/remyoudompheng/bigfft | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause |
| golang.org/x/crypto | v0.61.0 | BSD-3-Clause |
| golang.org/x/sync | v0.25.0 | BSD-3-Clause |
| golang.org/x/sys | v0.51.0 | BSD-3-Clause |
| golang.org/x/term | v0.49.0 | BSD-3-Clause |
| golang.org/x/text | v0.45.0 | BSD-3-Clause |
| modernc.org/libc | v1.80.1 | BSD-3-Clause |
| modernc.org/mathutil | v1.7.1 | BSD-3-Clause |
| modernc.org/memory | v1.12.1 | BSD-3-Clause |
| modernc.org/sqlite | v1.64.0 | BSD-3-Clause |

`github.com/mattn/go-isatty` and `github.com/ncruces/go-strftime` appear in
`go.mod` as indirect requirements but are not linked into these programs on
Linux.

The Terraform provider (`terraform/provider`, its own Go module, Go 1.27.3)
depends on the HashiCorp Terraform plugin libraries, gRPC and Protobuf. Their
licenses are **to verify** before the provider binary is distributed (some
HashiCorp libraries use MPL-2.0, which has file-level obligations).

## 4. Web console bundle (`web/`)

Runtime packages bundled by Vite (all other packages in the lockfile are
build/test tools):

| Package | Version | License |
|---|---|---|
| react | 19.3.1 | MIT |
| react-dom | 19.3.1 | MIT |
| scheduler | 0.28.0 | MIT |
| three | 0.188.0 | MIT |

Font: Bricolage Grotesque, `web/public/fonts/` — OFL-1.1
(`web/public/fonts/OFL.txt`).

## 5. Desktop app (`desktop/`)

`desktop/package.json` has no runtime dependencies; every package in the
lockfile is a build/test tool. A packaged installer (`electron-builder`) would
embed the Electron runtime and the Chromium/Node.js components it contains,
whose notices Electron ships with each release — **to verify** when installers
are first built (installers are not built today, see A4 G-9).

## 6. SDKs

The Python SDK (`sdk/python`) depends on `valkey-glide` (>=2,<3) and the Node
SDK (`sdk/node`) declares `@valkey/valkey-glide` (>=2 <3) as a peer
dependency. Neither is bundled in this repository; their licenses are
**to verify** before the SDKs are published.

<!-- REUSE-IgnoreEnd -->
