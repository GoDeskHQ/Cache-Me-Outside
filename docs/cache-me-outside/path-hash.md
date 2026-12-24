# Path hash (`PH*` commands)

A path hash is a key type (`TYPE` reports `pathhash`) that stores small field
maps under ordered, slash-style paths, and answers prefix questions about them
in one command: "which stored path is the longest prefix of this request
path?", "every stored path that prefixes it", "everything below `/api`".
Typical uses are routing tables, configuration trees and permission trees.

Code: `src/t_path_hash.c`. Tests: `tests/unit/type/path_hash.tcl`,
`tests/unit/cluster/path_hash.tcl`. All commands are in the `pathhash` command
group and the `@pathhash` ACL category.

## Commands

| Command | Syntax | Returns |
|---|---|---|
| `PHSET` | `PHSET key path [FNX \| FXX] FIELDS numfields field value [field value ...]` | `OK`, or nil when `FNX`/`FXX` blocks the write |
| `PHMSET` | `PHMSET key path FIELDS numfields field value [...] [path FIELDS ...]` | `OK`; all paths are written atomically |
| `PHGET` | `PHGET key path field [field ...]` | the values (nil for a missing field) |
| `PHMGET` | `PHMGET key path FIELDS numfields field [...] [path FIELDS ...]` | the values, in order |
| `PHGETALL` | `PHGETALL key path` | field/value pairs at the exact path |
| `PHEXISTS` | `PHEXISTS key path` | 1 or 0 |
| `PHCARD` | `PHCARD key` | number of stored paths |
| `PHDEL` | `PHDEL key path [field ...]` | fields removed; with no field, the whole path |
| `PHDELPREFIX` | `PHDELPREFIX key prefix` | paths removed below the prefix |
| `PHLONGEST` | `PHLONGEST key query [LENGTH] [WITHVALUES \| FIELDS numfields field ...]` | the longest stored path that prefixes `query` (or its length), optionally with values |
| `PHPREFIXES` | `PHPREFIXES key query [LENGTHS] [WITHVALUES \| FIELDS numfields field ...] [COUNT count] [MAXPATHLEN bytes]` | every stored path that prefixes `query` |
| `PHSCAN` | `PHSCAN key cursor [PREFIX prefix] [COUNT count] [WITHVALUES]` | next cursor and paths in byte order |

Names used by the upstream engine are accepted as aliases:
`PHPATHEXISTS` (= `PHEXISTS`), `PHPATHCOUNT key [PREFIX prefix]` (= `PHCARD`,
optionally counting below a prefix) and `PHPATHDEL key path [WITHSUBPATHS]`
(delete a path, or a path and everything below it).

## Example

```text
> PHSET routes /api/users FIELDS 2 handler users-svc timeout 30
OK
> PHSET routes /api/users/admin FIELDS 1 handler admin-svc
OK
> PHSET routes /api/users FNX FIELDS 1 handler other
(nil)
> PHSET routes /static FIELDS 1 handler cdn
OK
> PHLONGEST routes /api/users/admin/42 FIELDS 1 handler
1) "/api/users/admin"
2) "admin-svc"
> PHLONGEST routes /api/users/7 LENGTH
(integer) 10
> PHPREFIXES routes /api/users/admin/42
1) "/api/users"
2) "/api/users/admin"
> PHPATHCOUNT routes PREFIX /api
(integer) 2
> PHMGET routes /api/users FIELDS 1 handler /static FIELDS 1 handler
1) "users-svc"
2) "cdn"
> PHPATHDEL routes /api WITHSUBPATHS
(integer) 2
> PHCARD routes
(integer) 1
```

The prefix match is on bytes: the stored path `/api/users` is a prefix of the
query `/api/users/7`.
