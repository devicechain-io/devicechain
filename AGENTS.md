# DeviceChain — agent notes

Read [CLAUDE.md](CLAUDE.md) first: repository layout, build and test gates, conventions and license headers
apply to every contributor and agent.

**Before choosing or writing a helper**, read the matching practice in [backend/PRACTICES.md](backend/PRACTICES.md).
For SQL batch lookups, row locking, consistent reads, stale writes, the database clock, per-tenant sweeps,
Postgres error classification, caches or duration arithmetic, look the need up in
[backend/core/PATTERNS.md](backend/core/PATTERNS.md) and reuse what exists. Each entry names the helper, the
hand-rolled shape it replaces, an example call site and when not to use it. The catalog is generated from the
`Pattern:` blocks in package doc comments (format: `backend/tools/patterns/block.go`); a new shared helper in
`backend/core` adds its block, and `hack/check-shared-patterns.sh` fails a stale catalog.
