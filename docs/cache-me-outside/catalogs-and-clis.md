# Plan catalogs, command lines and management APIs: which is which

Several parts of the repository grew separately, so some names appear twice.
This page says which one each part of the product uses. Nothing here sets a
price: every rate is still a placeholder.

## Plan and price catalogs

| Catalog | Plan ids | Prices | Used by |
|---|---|---|---|
| `internal/cmod/config` (`config.Plans`) | `starter`, `standard`, `pro` | per deployment: `CMO_STRIPE_PRICE_<PLAN>` or `CMO_PRICE_CENTS_<PLAN>` | the production control plane `cmod` (billing, checkout, `internal/cmod/api/billing.go`) |
| `tools/meter/pricing.example.json` | `starter`, `standard`, `pro` | `null` (the meter refuses to bill) | the usage meter `tools/meter` |
| `tools/pricing/defaults.json` | `free`, `s-1`, `s-2`, `m-4`, `m-8`, `l-16`, `l-32`, plus add-ons | every rate is `"PLACEHOLDER"` (`quote()` refuses) | the pricing CLI `tools/pricing` |
| `tools/plans/plans.json` | `free` and sizes `s-1` … `l-32`, replica multiplier, commitments | numeric placeholder prices | the plan calculator `tools/plans` |

The two groups do not share plan ids. What a customer is billed for today is
decided only by `cmod` (`config.Plans` and the per-deployment price variables).
The size catalog (`free`, `s-1` … `l-32`) describes instance sizes but nothing
in `cmod` reads it.

Proposed single source of truth (needs a decision before prices are set):
keep the plan ids in `internal/cmod/config`, describe sizes and add-ons once in
`tools/pricing/defaults.json`, and generate or delete the other two files.
Until then, change a plan id in all four places at once.

## Two command lines named `cmo`

| Program | Language | Talks to | Purpose |
|---|---|---|---|
| `cmo` from `cmd/cmo` | Go, released as a binary (`cmo self-update`) | the control plane `cmod` over HTTPS | log in, manage instances, snapshots, SideKar memory, build cache, host tools |
| `tools/cli/cmo.py` | Python, stdlib only | one database over the wire protocol | data-plane helper: get/set/del, SCAN-based `keys`, stats, slowlog, `raw` |

The Go program is the supported `cmo`. The Python script is a data-plane helper
from the earlier tooling; a rename (for example to `cmo-data`) is proposed but
not made, because scripts may call it by name.

## Two management APIs

| API | Code | Base path | Deployed by |
|---|---|---|---|
| Control plane | `cmod` (`internal/cmod/api`) | `/api/...` (accounts, instances, nodes, SideKar, MCP, billing, admin) | `deploy/prod` (production) |
| Self-hosted tenant manager | `tools/mgmt/cmo_mgmt.py` | `/v1/databases` on port 8088 | `deploy/docker-compose.tenants.yml` (single-host tenant setup) |

New features go into `cmod`. The Python manager stays for the single-host
tenant stack; whether it should become a thin front end over `cmod` or be
retired is an open decision.
