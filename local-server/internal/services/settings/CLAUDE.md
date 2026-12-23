# internal/services/settings — the user's settings

**Every setting is a row in `app.db`.** A failed read is an error, never the default. A setting
with structure has a table of its own, where a row Kubetail cannot use is refused and listed with
its reason, never dropped. → [ADR: settings are rows in
app.db](../../../docs/adr/2026-11-24-settings-are-rows-in-app-db.md), [security
record](../../../../apps/desktop/docs/security/2026-11-25-settings-in-app-db.md).

**A single-value setting is a row of `settings`** (`scalar.go`): a dotted key (a multi-word
segment in snake case), a scope (`cluster_id` NULL for every cluster) and a `value`. It belongs
there when it is one value read and written whole, a value Kubetail cannot use can cost a
permission but never grant one, and the code names it.

- An `Entry[T]` is its key, default, strictest value, whether a cluster may have its own, and
  check; `T` is how it is stored (a bool as 0 or 1, an int64, a string, else JSON that refuses an
  unknown field).
- No row, or a NULL, is the default; a reset writes NULL; a row goes only with its cluster. A
  cluster's value is its own row, else every cluster's, else the default.
- A write runs the check first (`SettingRefusal`). A stored value Kubetail cannot use reads as the
  strictest value, else the default, logged by key and reason, never by value. A row no entry
  names is kept and ignored.
- **Adding a setting** is an entry, its typed methods, its wire field and its control: no
  migration, no statement. `tools.go` exports the tools' read and write, for `toolsettings` and
  `agent/chat`; `providers.go` the model providers' switches, for `providercredentials`;
  `monitoring.go` the triage model's, for `agent/monitor`, which writes it with the cancel it owes
  in one transaction.

**The modes and the always rules are `app.db` rows**: `permission_modes` by target and account,
`permission_rules` with `chat_id` NULL (a chat's are `agent/chat`'s). Each write is one
transaction, then notifies `appdb.KeyPermissions`. → [ADR:
permissions](../../../../apps/desktop/docs/adr/2026-11-25-permissions-are-access-levels-a-boundary-modes-and-rules-over-one-action.md),
[security record](../../../../apps/desktop/docs/security/2026-11-25-target-neutral-permissions.md).

- `ModeFor` is the account's row, else the target's `*` row, else `ask`; one Kubetail cannot use
  is read-only. `SetMode` and `ClearMode` take a listed cluster's id (`ErrClusterGone`,
  `ErrNoKubeContext`), a cloud account with no `/`, or `*`; else a `ModeRefusal`.
  `canonicalScope` lowers a cloud account or scope, as classifiers do.
- `CheckRule`, run on every write and read, refuses with a `RuleRefusal` what no rule may hold; a
  stored row it refuses reads as `permissions.Unread()` under its id. `AddRule` and `UpdateRule`
  check a cluster as `SetMode` does and answer a rule already held. `RuleColumns`, `ScanRules`
  and `RuleValues` are the encoding `agent/chat` shares.

**The `PATH` is one string, the `sandbox.path` setting** (`path.go`), written as in a shell's
startup file, `$PATH` by default. `parsePath` splits it before expanding: each element is exactly
`$PATH`/`${PATH}` or a typed folder (absolute, `~/`, `$HOME/`, `${HOME}/`). `CheckPath` refuses
the whole value, naming the element, for `$PATH` mixed with text, any other `$`, a relative path,
`..`, the home itself, an empty element or a NUL. **`ExpandPath` splices the shell's `PATH` in
already split**, so nothing it lists is ever typed, and joins a typed folder to the canonical
home. `SetPath` notifies `appdb.KeySandboxPath`. A stored value the grammar refuses is read with
its `Refusal`, one that is not text as an empty value with its own. → [ADR: the sandbox path is
one setting](../../../../apps/desktop/docs/adr/2026-11-24-the-sandbox-path-is-one-setting-the-user-writes.md).

**`Service` holds the login shell's last `PATH`** in `shell_path`, a copy no row of which is
refused. On a machine with no sandbox its path methods answer `ErrNoSandbox`.

- **`SetShellPath`**, one at a time and bounded by `DiskTimeout`, retakes the boundaries' snapshot,
  then stores the `PATH`, and pings `KeySandboxPath` whether or not it changed; an empty one is
  `ErrEmptyShellPath`. A change logs a tracked tool's move, after the write.
- `RefreshPath` runs the shell, then `SetShellPath`; a read that fails or answers no `PATH` keeps
  the last and sets the fault.
- **`RunPath` reads both rows in one read transaction**: `Search`, the value expanded, and
  `NoWrite`, every shell folder whatever the value says plus each typed one. A refused value is a
  `PathRefusal`, so no run starts. `PathFolders` is bounded by `DiskTimeout`.

**`RunCheck.Folders` (`checkrun.go`) is the one rule** a run and Settings both read. Every folder
passes `filterDir` (`sandbox.SearchFolder`, `node_modules`; `Shared` marks a folder a non-admin
group can write). A shell folder is searched only when open (under an `Open` Read path and no Deny
path, as files) and unshared; a typed one when `foldercheck.Check` passes it for a read, so a
link or another spelling is left out naming the folder to type. A folder already searched is not
searched again, compared as files. `Addable` marks a shell folder left out only for being closed
or shared, that no typed folder covers, whose target could be typed.

**A folder grant is checked by `foldercheck`** (`CheckFolder`, `CheckStoredFolder`, which
`services/foldergrants` takes as its `Checker`) against the boundaries' snapshot and the `PATH`'s
NoWrite folders.

- **The service holds the boundaries as a snapshot** taken by each `SetShellPath`, or on first use;
  checks re-resolve its paths but never re-run the boundaries function. A check reads the snapshot once
  and expands the `PATH`'s NoWrite folders over its home; a read that fails is an error, never a
  `foldercheck.Refusal`. `SandboxReads`, the groups
  Settings draws as what every run reads, runs the boundaries function afresh, as a run does. Every read of the boundaries goes through `scanBoundaries`,
  which joins the one in flight, so a stuck mount strands one goroutine however often callers retry;
  a caller that finds it past the bound fails at once. One a caller gave up on is kept when it
  ends, if none is held, and pings `KeySandboxPath` once.
- Every disk read goes through `readWithin`, bounded by `DiskTimeout`. With no sandbox every folder
  is refused. → [ADR: a folder grant is
  checked](../../../../apps/desktop/docs/adr/2026-10-04-a-folder-grant-is-a-rule.md), [security
  record](../../../../apps/desktop/docs/security/2026-10-04-path-grants.md).

**The registered executables are `executables` rows**, probed beside `CuratedExecutables`.
`CheckExecutable` checks a register and every read: a refused row is listed with its `Refusal`,
never probed, and removable. A stored name is `ErrExecutableListed` before any check. A write
notifies `appdb.KeyExecutables`.

**Where a new chat's sandbox starts is `sandbox.defaults.enabled` and
`sandbox.defaults.capabilities.<key>`** (`sandboxDefaultsEntries`), per cluster. The composer alone
reads them. With no sandbox `Service` reads the declared ones and refuses writes. →
[ADR](../../../../apps/desktop/docs/adr/2026-12-22-a-sandboxs-capabilities-start-at-their-scopes-default.md).

**The cloud platform switches are `sandbox.<platform>.enabled` settings**, each on by default
([ADR](../../../docs/adr/2026-11-18-every-cloud-platform-is-on-until-the-user-turns-it-off.md)).
`GetCloudPlatformSwitches` reads all four in one read; a value Kubetail cannot use is off. A failed
read is off, but in Settings an error. `WatchCloudPlatformSwitchesState` sends each write.

**The timestamp settings are `timestamps.timezone`, `timestamps.format` and
`timestamps.precision`** (`timestamps.go`), for every cluster: how a time is written. A zone is `UTC`, `system`, or a place's IANA name (`timezoneName`) `time.LoadLocation` knows
(`time/tzdata` backs Windows). Each read and write carries the machine's zone
(`systemtimezone`), which `Location()` resolves `system` to. A write notifies
`appdb.KeyTimestampSettings`, as does a change of that zone (`StartSystemTimezoneWatch`).
