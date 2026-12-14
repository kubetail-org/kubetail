# Local Server ADRs

These ADRs record the Local Server's decisions: its services, its agents and its contract with a host app. A decision that holds for the whole repo goes in the repo's [`docs/adr/`](../../../docs/adr/README.md), whose README sets the rules every sequence follows: filenames, frontmatter, sections, status and the exemption from "describe the present". [`TEMPLATE.md`](TEMPLATE.md) is this sequence's copy of the template.

The Local Server's decisions before it left `apps/desktop/` are in [`apps/desktop/docs/adr/`](../../../apps/desktop/docs/adr/README.md), with scope `server` or `sidecar`. They stay there; a decision that replaces one is written here and supersedes it there.

What differs here:

- **`scope`** is one of `server`, for the Local Server alone; `host-contract`, for what it and a host app promise each other ([`host-contract.md`](../host-contract.md)); or `repo`, for its tooling and jobs.
- **Link by a path relative to the linking file**: `docs/adr/…` from `local-server/CLAUDE.md`, `../docs/adr/…` from a guide one folder down.

## Index

| Date | ADR | Scope | Status |
| --- | --- | --- | --- |
| 2026-12-14 | [Pin the shared folder layout by its fixture, and keep the layout package internal](2026-12-14-pin-the-shared-folder-layout-by-its-fixture-and-keep-the-layout-package-internal.md) | host-contract | Accepted |
