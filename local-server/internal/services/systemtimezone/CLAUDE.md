# internal/services/systemtimezone — the machine's time zone

**The one reader of the machine's zone**, for the agent and every window: nothing else reads
`/etc/localtime` or the registry's zone, and nothing reads `time.Local` for the system
zone, which Go fixes at start. **Outside its tests it imports nothing of Local-Server's but the
leaf `dirwatch`**, so both can move. → [ADR](../../../docs/adr/2026-12-20-read-the-machines-time-zone-in-local-server.md),
[ADR](../../../docs/adr/2026-12-21-share-the-macos-folder-watch-through-dirwatch.md).

- **`Zone()` reads afresh on every call**, and every read counts toward the notices: listeners
  hear once per change, and a zone any caller saw never changes back unheard. A listener that
  falls behind skips to the latest zone, so hear a notice as "read again". A change is a new
  `source`, what the zone was read from, not a new name, which a zone may lack.
- **Unix reads `/etc` alone, never `TZ`**: the location from `/etc/localtime`'s own data, the
  name from its link target, else from `/etc/timezone` when `/usr/share/zoneinfo` holds the same
  data under it. No `time.LoadLocation`, which reads `ZONEINFO`; every file through `readSmallFile`.
- **No timer.** The OS says when the zone changes, and the app calls `Reread` on each poke as
  the backstop. A watch the OS refuses is logged, and pokes alone carry it.
- **Watch the folder, never the file**: a change of zone replaces the `localtime` link, and a
  watch on the link follows it to the old target. Linux is `fsnotify` on `/etc`, filtered to
  `localtime` and `timezone`. macOS is `dirwatch`'s kqueue on `/private/etc`, where any entry
  signals: `fsnotify`'s kqueue backend sees no replaced link.
- **Windows asks `RegNotifyChangeKeyValue` on one locked OS thread**, since a notification ends
  with the thread that asked for it, and re-arms it before signalling, so no change falls between.
- **`zones_windows.go` is generated**: move `cldrRelease` in `genzones.go`, then
  `go run genzones.go` here. Never edit the table.
