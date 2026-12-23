# Local-Server — Go backend

A Go binary a host app starts (the desktop's Tauri host). It serves GraphQL and gRPC
and owns all Kubernetes logic, with **no TCP**. **What a host and the server
promise each other is [`docs/host-contract.md`](docs/host-contract.md)**; change both sides
together. **It places Kubetail's folders itself** (`internal/app/layout`), as the host does from
the same roots; `layout/testdata/layouts.json`, not the package, is the contract. →
[ADR](../apps/desktop/docs/adr/2026-11-23-the-local-server-places-kubetails-folders-itself.md),
[ADR](docs/adr/2026-12-14-pin-the-shared-folder-layout-by-its-fixture-and-keep-the-layout-package-internal.md).
Tests point the roots at `t.TempDir()` (`scratchRoots`). `scripts/` holds the desktop's dev and
uninstall scripts, which import `layout`. Decisions: [`docs/adr/`](docs/adr/README.md).

**`<data>/server/app.db` belongs to `internal/appdb`, and the app owns it.** `build`
(`internal/app/build.go`) opens it before any service, under the data directory's lock, and hands
the `*appdb.DB` to each service that uses it; a service closes only the statements it prepared.
`appdb.Open` gives a one-connection migrated writer and a `query_only` reader. A service's
statements are a `sqlstmt.Set` on `db.Write, db.Read`. Tests open the DB through `appdb/appdbtest`,
never `appdb.Open`. **The change bus**: `Notify(key)` after commit, never in it;
`ListenForChanges` before the first read; never count notices, which coalesce. Ids are `NewID()`
(UUIDv7); `ValidateUUID` accepts only canonical v4/v7.
→ [ADR: the app owns app.db](docs/adr/2026-09-16-the-app-owns-app-db.md).

## Directories

**`app/paths.go` names every path under the three directories** (its doc comment is the tree),
the data and cache ones in their `server/`.
Each owner gets its own `Paths` (`cluster.Paths`, `bash.Paths`), naming no other; the run folders
(`rundir.Paths`) are the app's, which sweeps them at start and hands them on. **Each subtree
has one owner**, which makes it 0700, sweeps and removes it.

**`layout.ResolveFolders` follows links once, before the log opens**, checks the layout, then makes
the data and cache 0700. `Config.Folders` is resolved and fenced (`DeniedDirs`) at the roots;
`makeSubfolders` refuses a linked subfolder; nothing writes a link's parent. The fence also
holds `Layout.Others`, a release's config: a missing one is made at start,
since bwrap hides only what is there. →
[ADR](../apps/desktop/docs/adr/2026-11-24-follow-a-link-to-a-kubetail-folder-once-at-start-and-refuse-one-below-it.md),
[ADR: each file in the platform's directory for its
kind](../apps/desktop/docs/adr/2026-09-27-kubetails-files-follow-the-platforms-directory-kinds.md).

**One Local-Server per data directory.** `build` makes `<data>/server`, then locks
`<data>/server/server.lock` (`internal/lib/filelock`) before anything opens a file there; the lock is the runtime's first part, so it closes last. A
second Local-Server fails `app.New` (*another Kubetail is using `<data>`*), printed as `FATAL`. The
kernel drops the lock when the process ends, a crash included. `build` runs after the `--keys-fd`
re-exec, which a lock would not survive, and the `sandbox-*` subcommands never take it. **Never
delete `server.lock`**: a second process would lock a new file under the same name while the first
still holds the old one.

## Guides

This file holds the process, its directories, the layering, the socket, the security invariants,
the small services and the conventions every package follows. The larger packages have their own:
`internal/services/cluster`, `services/logs`, `services/settings`, `services/systemtimezone`,
`services/providercredentials`, `services/connectors/internal/oauthconn`, each connector under
`services/connectors/`, `internal/llm`, `internal/run`, `internal/tools` and `internal/agent`.

## Layout

`main.go` is lifecycle only; `internal/app` is the composition root; GraphQL is `graph/`.

**`build` fills one `Runtime`** in stages (`internal/app/build*.go`), a field per service. A
service never sees the runtime: it takes constructor arguments. Field order is build order is start
order (`rt.add`); stop and close reverse it. An edge back to a later service is a setter
(`SetFolderGrants`, `SetCacheFiles`). **kubeconfig before cluster is load-bearing**
(`build_test.go`). → [ADR: the runtime is built in order](docs/adr/2026-10-06-the-runtime-is-built-in-order.md).

**`main` runs `sandbox.Main` and `outside.Main` first**, then `scrubExecEnvironment`
(`scrubexec_unix.go`): started with a provider key variable set, it execs itself once with
the keys on a pipe named by `--keys-fd` and the variables left out, so the launch strings the
kernel keeps hold no key. The flag is the re-exec's alone; one naming anything but a readable pipe
stops the start. Then it tightens the umask (the original becomes `Config.UserUmask`), parses
flags and installs the logger. `run(ctx, cfg, …)` is the tested seam; only `main` sets
`RunLoginShell`, so tests never spawn a shell. `main` is tested in the test binary started as
Local-Server (`runMain`, `TestMain`'s `childEnv`); such a test fails before `app.New`, which would run
the real shell. `New` runs the login shell **before anything reads the environment**. **`READY`
promises a socket, not a finished startup**: it prints after the bind, before `Start`.

**Logging** (`internal/lib/logging`): one JSON object per line, keyed as the host keys its own;
**nothing here formats a human-readable line**. `server.log` is rotated by size in the layout's
log folder, made owner-only (`openLog`); a folder or file it cannot make or open leaves it on
stderr and never stops it. → [ADR: JSON logs rendered by the host](../apps/desktop/docs/adr/2026-09-08-json-logs-rendered-by-the-host.md),
[ADR: two processes, two log files](../apps/desktop/docs/adr/2026-09-08-two-processes-two-log-files.md).

- `graph/` — resolver deps are non-nil; tests wire fakes. A domain refusal reaches the wire as
  `KUBETAIL_VALIDATION_ERROR`, or a code of its own when the webview draws it, through a mapper
  in `graph/util.go`. A chat's folder grant mutation takes a non-null `chatID` and refuses an
  empty one (`requireChat`), and an always one refuses an empty `clusterID` (`clusterPlace`):
  neither widens to every chat.
- `proto/` — the gRPC contract with the host, compiled to Go in `grpc/` (committed, by `make
  generate-desktop`) and to Rust by the host's `build.rs`.
- `grpc/` — committed protoc output, from `make generate-desktop`; it owns `IsGRPCRequest`.
- `internal/` → [ADR: services, lib and the rest](docs/adr/2026-10-06-local-server-packages-group-into-services-lib-and-the-rest.md):
  `services/` holds state outliving a request, reached from `graph/`/`grpc/`; `lib/` holds no
  Kubetail domain, and `lib` is never a package name. `apimeta` is the wire vocabulary no service
  owns (the delta frame, `ObjectID`, `ClusterID`, `ChatID`); `sqlstmt` is a store's statement table
  (→ [ADR](docs/adr/2026-09-16-sqlstmt-prepares-a-services-statements.md)).
- **`sqlitepool` is the one home of the SQLite open contract**: every pool is a `Pool`, whose close
  returns once its connections have closed, so a store deletes its file straight after closing. A
  file closes all its pools under one `CloseBudget`; one a connection outlives is kept as stale
  (the cluster and logs guides).

**The folders are layers**; an import points only right to left:

```
lib → appdb → llm → run → services → tools → agent → app
```

`TestInternalFoldersAreLayers` fails on a backward edge: move the package, never add the edge. →
[ADR: folders are layers](docs/adr/2026-10-07-local-server-folders-are-layers.md).

## Shutdown

`main.go`'s `http.Server` speaks `app.Protocols()` (HTTP/1.1 plus unencrypted HTTP/2).
**`shutdown.go` stops in order**: `srv.Shutdown` (stops listening; its hook runs `CancelStreams`, so
SSE and gRPC streams end at once; requests get `requestGrace`, 10s) → `CancelStreams` again, since
`Shutdown` does not wait for its hooks → `CloseRequests` (a later request gets a 503; every handler
still running is cancelled, its connection cut if the grace ran out) → `WaitRequests` (every HTTP
handler, then gRPC `Stop`) → `stop` → `Close`. One watchdog bounds the whole stop at
`shutdownBudget` (20s): it removes the socket file, logs every goroutine's stack and exits 1. The
host's kill (`SERVER_SHUTDOWN_GRACE`) sits above the budget. Traps:

- Cancel per request, never via `http.Server.BaseContext`, which kills the shared connection.
- Handlers are joined before `stop`, and loops before `Close`, after every `Shutdown`: `Shutdown`
  counts streams, not handlers, and a gRPC method handler outlives its `ServeHTTP` once the client
  resets the stream.
- Nothing after the grace has a deadline but the watchdog.

## Security invariants

Full picture: [`docs/security-model.md`](../apps/desktop/docs/security-model.md).

- **Every endpoint is an argument** (`configFromArgs`). The environment reaches the config only
  through `applyEnvOverrides`, a no-op without `-tags debug` (`make build-desktop-server-dev`),
  via the `getenv` it is handed; `KUBETAIL_FAULTS` is among what it reads. A release build reads
  only `KUBETAIL_LOG_LEVEL` (a log level redirects nothing) and the folder roots
  (`layout.RootsFromEnv`, which the host reads too) directly, and, through `Config.Getenv`
  once the login shell's import is in, the Google project and `OLLAMA_HOST`.
- **Provider keys are the exception**: one variable per provider, read once per launch in every
  build, registered with `safe.AddSecret` before the logger exists, then stripped from the process
  (`takeProviderKeys`). The login shell's keys (the launch's winning) join `Config.LLMKeys` and are
  never set on the process. `config_test.go` pins it. → [provider keys from the login
  shell](../apps/desktop/docs/security/2026-10-07-provider-keys-from-the-login-shell.md), [cloud providers from the
  environment](../apps/desktop/docs/security/2026-09-12-cloud-providers-from-the-environment.md).
- **Only the host process may connect.** `ipc.Authenticated` checks the peer's pid against
  `--host-pid`. A signed macOS build also checks the peer's signature and pins its pid. A client
  answers a challenge first (`ipc.AnswerChallenge`). Socket and pipe are owner-only. Never widen it
  or add a TCP listener. The GET transport beside POST and SSE (`server.go`) is harmless only
  because the transport is local.
- **No keyring read precedes the first verified peer.** →
  [ADR](docs/adr/2026-12-10-a-macos-credential-is-bound-to-the-signed-local-server.md).
- **Redaction happens at write time, off the body's own group and kind** (`kubestore/objects.go`);
  a read path never re-derives it. It fails closed (check a `Nested*` read's `err`, not `found`). A
  cache file holds cluster data in the clear, by decision. → [ADR: the cache is ordinary application
  data](docs/adr/2026-09-02-the-cache-is-ordinary-application-data.md), [ADR: a keyed fingerprint of
  each redacted value](docs/adr/2026-11-30-store-a-keyed-fingerprint-of-each-redacted-value.md).
- **Reading a kubeconfig can execute code** (`exec` plugins, on every probe). Widening what is
  probed widens what runs.
- **Diagnostics exclude request data.** The GraphQL presenter logs operation type, Go error type,
  the wrapped cause's type, whether it is a cancel or the request's context ended, and `code` only.
  Everything else renders through `internal/lib/safe` at the sink, so a plain
  `slog.Error("…", "err", err)` is correct; a non-string, non-error value logs as its type. A
  persisted message is rendered where it is recorded (`supervisor.Fail`). Auth projections omit
  tokens.
- **A restored account is display-only.** The engine verifies the ID token and its nonce at
  sign-in; at launch the account is read back from its `oauth_connections` row. Keep it out of
  authorization.
- **Local-Server runs the user's `az`, `gh` and `gcloud`** off `PATH`, with fixed arguments (`az`'s
  but for a tenant the account holds), and never logs or keeps their output; a token one gives is
  held in memory under `safe.AddSecret`.

## Small services

**Memory (`services/memory`): one row per memory**, scoped to a cluster or every cluster.
`checkMemory` guards every write; `ScopeBudget` caps a scope. The model's writes reach only
memories it wrote (`ErrUserMemory`); the dialog's make a memory the user's. The `Memory` tool asks
only for `scope: everywhere`, after a dry check. **A memory the user wrote is a request; one the
model wrote is information.** Each scope also holds the user's custom instructions, one row in
`custom_instructions` under `CustomInstructionsBudget`, which only the dialog writes; `Section`
carries every cluster's, then the cluster's, ahead of the memories. `Clear` deletes one scope's memories, both authors', and its instructions in one transaction; every cluster's scope is its own rows alone. → [ADR](../apps/desktop/docs/adr/2026-09-24-memory-is-rows-scoped-to-a-cluster-or-every-cluster.md),
[security record](../apps/desktop/docs/security/2026-09-24-memory.md).

**User's variables (`services/envvars`): one row per variable**, for every cluster or one, with a
`Target`: commands in the sandbox, outside it, or both. `Check` guards every write and every read
against the target; a stored row it refuses is listed with its `Refusal` and given to no command.
`For(cluster, sandboxed)` is what a command gets: every cluster's, the cluster's value in place of
one of the same name. When a command reads it is `internal/tools/CLAUDE.md`. GraphQL lists carry no
value: `Value` and `ShellValue` read one, for the webview to show. **`Import` adds
what the login shell exports** (`WithAccountShellReader`, absent on Windows) to every
cluster's sandboxed list: only names `importable` offers, what `Check` passes, a credential's too (the webview masks
every value), never one held. The mutation takes names alone and reads each value again. →
[ADR: rows](docs/adr/2026-11-20-a-setting-with-scopes-is-rows.md),
[ADR: either side of the sandbox](../apps/desktop/docs/adr/2026-11-20-the-users-variables-reach-commands-on-either-side-of-the-sandbox.md),
[security record](../apps/desktop/docs/security/2026-11-20-the-users-variables.md),
[import record](../apps/desktop/docs/security/2026-12-01-variables-imported-from-the-login-shell.md).

**Folder grants (`services/foldergrants`): the one owner of `folder_grants`**; each grant's
`Place` is a chat, a cluster or every cluster. A grant is checked by `settings.Service` (the
`Checker`) when written and read. `ForRun(cluster, chat)` builds a run's folders: the chat's,
the cluster's, then every cluster's; none without a sandbox, a failed read an error.
**A chat's run passes its chat's stored cluster.** A gone place or unknown id is
`ErrNotFound`. A caller in its own transaction uses `StoredIn`. →
[ADR](docs/adr/2026-12-08-give-the-folder-grants-table-one-owning-service.md),
[security record](../apps/desktop/docs/security/2026-12-08-one-owner-of-the-folder-grants.md),
[by cluster](../apps/desktop/docs/adr/2026-12-09-grant-a-folder-to-every-chat-on-one-cluster.md).

**Tool settings (`services/toolsettings`): a `tools.<name>.enabled` row of `settings` per tool,
overriding on.** Only every cluster's scope is written; turning a tool back on keeps its row; a
value Kubetail cannot use is off. A row for a tool the box lacks, or turning off an `AlwaysOn` tool
(TaskStop), is ignored. The chat service reads it where it reserves a turn. →
[ADR](docs/adr/2026-11-21-tool-settings-are-rows-in-app-db.md),
[security record](../apps/desktop/docs/security/2026-11-20-the-user-turns-tools-off.md).

**Notifications (`services/notifications`): a row per event a producer reports**, and a delivery per
row queued for the OS. **A producer calls `Insert` in the transaction that decides its event**, on
one `On(tx)` for all of that transaction's inserts, and notifies `KeyNotifications` after its
commit; a stored `event_key` writes nothing. `Insert` refuses a category, event type or destination
type the service lacks, and a value over a bound, never cutting one: a producer bounds its own text
first. It queues the delivery from `notifications.os.enabled`, and holds the cap
(`maxNotifications`), read rows first. The sweep deletes what was read
`notifications.retention_days` ago; nothing else deletes a row. Its reads are `WatchCollection`,
`WatchUnreadState`, `WatchSettingsState` and `SubscribeOSNotificationEventFeed`. **The feed reads
every delivery past the newest it sent**, so a burst past its window loses nothing still stored. A
toast or a sound that answers the user's own action is feedback, which the webview draws alone: it
is never a notification.

**Connectors (`services/connectors`): an account on a service that Kubetail signs in to, and whose
requests it may then sign**, one package each. Each has `New`, `State`, `WatchState`, `Connect`,
`Disconnect` and `Close`; a model provider's connector is also its `providercredentials.Connector`.
**Each `New` is `Restoring` and makes no keyring call**: it reads on a goroutine, `Restored()`
closes once it has published, a credential asked for meanwhile waits, and a change answers
`ErrRestoring`. The restore reaches no network, and `Close` leaves a keyring call that never
answers behind. → [ADR](../apps/desktop/docs/adr/2026-11-20-a-launch-restores-keyring-credentials-in-the-background.md).
**A connector outside `oauthconn` (`openrouter`, `github`, `aws`) keeps one keyring entry, and an
entry present is connected**: a newer `schemaVersion` is left, an entry this build cannot use is
deleted, and an unreadable keyring writes nothing. Its `Connect` checks the keyring before any
browser opens, and is refused during an attempt, while connected and in `Failed{NotDeleted}`. Its
`Disconnect` drops the credential from memory first, then deletes the entry; a refused delete is
`Failed{NotDeleted}` and returns the error.
The root package is their vocabulary; `oauthconn` is in `connectors/internal/`; `catalogsync` and
`signer` in `services/internal/`. → [ADR](../apps/desktop/docs/adr/2026-11-19-a-connector-is-one-package-and-its-machinery-is-internal.md).

**`catalogsync` is a provider's catalog's only writer**: it reads when the credential changes, on a
poke and every six hours, and empties the catalog while there is no credential or the provider is
disabled.

**Kubeconfig (`services/kubeconfig`): the one reader of the user's kubeconfig.** Nothing else
watches the file, calls `clientcmd` or builds a `rest.Config`. `New` reads nothing, not even
`KUBECONFIG`; `Start` reads, after `app.New`'s shell import, so a GUI launch sees the login shell's
file list. `Close()` ends every subscription in the process, so only the app calls it.

- `RESTConfig(contextName)` reads one snapshot per call, is not memoized, and takes only a config
  the loading rules produced. Its cache key excludes the context name, covers static
  exec/auth-provider config and `proxy-url`, and length-prefixes every value.
- **A merge with no contexts at all is never published**, since `clientcmd` truncates before it
  writes. A reload stats the chain before and after its load and drops a load any file changed
  under.
- Watches are pull-first: a 30-minute tick under fsnotify and pokes. **Keep the tick under any
  new push layer.** macOS adds `kqueue` on a link's folder: fsnotify misses re-pointed links.
  Use `resolvePaths`; paths share one namespace (no `filepath.EvalSymlinks`, which matches
  nothing on macOS).

**Resync (`services/poke`)**: a wall-clock gap detector plus a broadcast hub. `Poke(src)` never
blocks. A poke is a fan-out, never a cascade through spec counters or conditions. →
[ADR](../apps/desktop/docs/adr/2026-08-09-poke-resync-fanout.md).

### Cloud logins

Each holds what a run's proxy under `internal/run` signs with.

- **Azure (`services/azureauth`)**: the user's `az` login, discovered when a run first asks, and
  again once `azureProfile.json`, `config` or `clouds.config` changes. One discovery runs at a
  time, apart from any run's context: a run with no account waits for it until its own context
  ends; one with an account does not. A discovery whose `az` did not run to an answer (`ErrNotRun`)
  keeps nothing; an `az` before 2.73, which asks IMDS, is no login. A token is per tenant, one fetch
  at a time, kept until five minutes before expiry; `Drop` forgets one Azure answered `401`. **Each
  discovery drops every held token**, and a token `az` gave while one completed is not kept: the
  user may have signed in as someone else. Every failure is `ErrNoToken`. →
  [ADR](docs/adr/2026-11-17-a-sandboxed-command-reaches-azure-through-a-token-injecting-proxy.md).
- **GitHub (`services/githubauth`)**: the user's `gh` token, the GitHub proxy's while the GitHub
  connector is signed out. `gh auth token` runs on first use with no stdin, prompts off, killed
  past 10 s; the token is held five minutes and never written. `gh` runs at most once a minute: a
  failure is held that long, and `Refused` (an upstream `401`) drops the token only a minute after
  the last run. Concurrent reads share one run.
- **AWS (`services/awsauth`)**: a `Service` per profile, the one the run's kube-context names
  (`kubeconfig.AWSProfile`), else the SDK's default chain, resolved only when a request needs it.
  A chain is fixed at load, so it is loaded again after a load yields none, a retrieval fails or a
  `Drop`: new profiles or keys need no restart. It holds the secret key and session token under
  `safe.AddSecret`, forgets them on refresh or `Drop`, and answers a failure as a `NoLoginError` naming the profile, not the SDK's
  text. **Each retrieval and each `Drop` takes one turn**, so what `safe` blanks is what the cache
  last answered; a retrieval holds the turn until the SDK's refresh ends, even once its caller has
  given up, or until `retrieveTimeout`, after which its chain is unloaded. **A `credential_process`
  runs quiet** (`process_unix.go`): no stdin, no stderr (the host logs Local-Server's stderr as is),
  in a session of its own so it has no terminal to prompt on. Its one-minute timeout kills its process
  group; a descendant that left the group is waited for no longer than `helperWaitDelay`. A role assumed from a source profile's
  process is no login. The package is Unix-only: Windows has no sandbox to reach AWS from. →
  [ADR](docs/adr/2026-11-18-a-runs-aws-identity-follows-its-chats-cluster.md).
- **Google Cloud (`services/gcpauth`)**: `gcloud config config-helper`, as
  `gke-gcloud-auth-plugin` runs it. The token is held until a minute before expiry, a failure for
  30 s, one run shared among callers. The read after a `Drop` forces gcloud to refresh, which
  otherwise answers its own cached token. Its stderr is never read. →
  [ADR](docs/adr/2026-11-17-google-cloud-is-reached-with-the-active-gcloud-accounts-token.md).

## GraphQL

`graph/schema.graphqls` is authoritative and feeds the webview's codegen: one file, sectioned by
noun, `Query`/`Mutation`/`Subscription` at the end. `make generate-desktop` runs gqlgen and the
codegen; implement the panicking stubs gqlgen appends to `schema.resolvers.go`. Renaming a schema
file is a two-pass regen: delete the old `*.resolvers.go` between passes and check no body came
through as `panic("not implemented")`.

**A read is named for its contract.** Choose the contract from
[`docs/read-contracts/`](../apps/desktop/docs/read-contracts/README.md). A service or store method is named
and ends as [`go.md`](../apps/desktop/docs/read-contracts/go.md) states; a field is named and described,
and its resolver reports a failed stream, as
[`graphql.md`](../apps/desktop/docs/read-contracts/graphql.md) states. **A collection watch item is
whole**: a resolver under it is nullable or cannot fail (`TestCollectionWatchItemsStayWhole`).

## Patterns

- A type's methods live in the type's file; a helper belongs to whoever calls it, and only what
  more than one needs goes on the service.
- Pub/sub: unkeyed → `gochan` (`watch` for latest-value with a seed, `broadcast` for fan-out);
  keyed → `gobus` (`watch` delivers nothing until the next send; `conflate` for bursts). Never
  hand-roll a subscriber map.
- Fan-in from producers that come and go → `gochan` `mpsc` with `WithKeepOpen`, a sender per
  producer; without the option the hub closes for good once no sender is open.
- **Every outgoing request names the app** (`version.UserAgent()`) ahead of its own: a new
  `http.Client` takes `version.Transport`, a proxy calls `version.Prefix`. Exception: the AWS SDK
  appends the bare token.
- Work to do is a queue, not a bus: `internal/lib/workqueue`, one `Queue` per job. `Done` is owed
  for every key taken.
- **Production code reaches the API server through `kubeconn.Connection`'s `Dynamic` client or raw
  requests on its `HTTPClient`.** Never import `k8s.io/api/...`, `client-go/discovery` or the typed
  clientset: `kubernetes/scheme` links every API group, about 16 MB. Tests may.
  `scripts/check-deps.sh` fails on them, for the platform it runs under
  (`make vet-local-server FULL=1`).

## Persisted formats

[`docs/persisted-data.md`](../apps/desktop/docs/persisted-data.md)'s *How a change ships* is the procedure for
each kind of change. Local-Server's side:

- **A SQLite schema** (`appdb`, `kubestore`, `logstore`): the next numbered `*.sql` plus its
  SHA-256 line in the package's `shippedMigrations`; `TestAShippedMigrationIsNeverEdited` fails on
  a changed, added or missing file. A migration past `0001` ships with a test that builds the
  previous schema from the frozen files, seeds it, migrates and reads the seed back. **Rebuilding a
  `kubestore` table a trigger names** fails at `ALTER TABLE … RENAME`: drop the triggers first and
  recreate them after. **Every name in a schema follows
  [`docs/schema-naming.md`](../apps/desktop/docs/schema-naming.md).**
- **A JSON column** rides `app.db`'s version, so its change is an `app.db` migration;
  `chats.sandbox_json` has its own.
- **A path under `<data>` or `<cache>`** is never renamed, moved or removed; a new path is its
  owner's to create.

**A refusal reaches the user.** `sqlitemigrate` refuses a newer file with `*NewerSchemaError`,
which `build` turns into *app.db was written by a newer Kubetail (…)*, logged as `app init`. When
`app.New` fails, `run` also prints `FATAL <reason>` on stdout, as `main` does for a bad flag or
root; the host shows it on the start screen. Tests use `sqlitemigrate/sqlitemigratetest`
(`StampNewer`, `Checksums`).

## Tests & checks

- Resolver tests stand up `graph.NewServer(ctx, &graph.Resolver{...})` + `POST /graphql`;
  lifecycle tests stand up `app.New(...)`.
- A fixture that needs a stored status writes it with `beehive.NewAdminClient`, never by
  registering a controller. A controller's own writes are asserted by calling `Reconcile` against a
  stubbed `ControllerClient`.
- The one wait failsafe is `testutil.Timeout`. `testutil.Probe[T]` drops the oldest, so a consumer
  doing edge detection needs a lossless fan-out instead.
- A test outside `services/cluster` that needs a real cache store uses `cluster/clustertest`; its
  `Connection` is one a test can `Retire`.
- **CI vets every build `scripts/lib/go-builds.sh` lists**: each GOOS, linux/arm64, `debug` over
  the packages whose files it changes (derived with `go list`) on Linux and, with cgo, on macOS,
  and `livecache,liveswitch` together over `internal/agent/catalog`. Each platform is a leg running
  `make vet-local-server FULL=1` under its `GOOS` and `GOARCH`, which runs go vet and the
  `go fix` check under each tag, and the deps check on the untagged build. `make staticcheck-local-server` runs staticcheck
  over every build at once. CI vets darwin on a macOS runner, with cgo, and runs staticcheck there
  over darwin's builds alone. A new split or tag joins that list and `ci-local-server.yml`'s vet matrix.
- **CI's race step runs `go test -race -short ./...`** with `GORACE=atexit_sleep_ms=0`, as
  `make test-local-server` does: `checkptr` off for `modernc.org/...`,
  and `-race=false` for `modernc.org/sqlite/lib` alone. Never widen that to `modernc.org/...`:
  without `libc` instrumented, the detector reports false races. A sweep too slow for the race
  detector shrinks under `testing.Short()`; a test never skips under it.
- **The nightly stress run** (`stress-local-server.yml`) runs every desktop runner, `-shuffle=on
  -count=3`, a job per `-cpu` value (1 and 4; the `cpu` dispatch input is a JSON array), each with
  `-race` (instrumenting modernc's SQLite, `checkptr` included, as the backstop) and without, and
  sets neither `-short` nor `GORACE`. A test that hangs under `-cpu 1` is a finding. An issue's
  command reproduces it from the repo root: `go -C local-server test -race -cpu 1 -shuffle=<seed> -count=3 ./internal/agent/chat`.
- **Coverage is `coverage-local-server.yml`'s `Measure`**, one runner per OS: the suite untagged
  and, on Linux alone, with `-tags debug`, both with `-coverpkg=./...` and, as the release is
  built, cgo on macOS alone
  ([ADR](docs/adr/2026-12-10-the-macos-local-server-calls-system-apis-through-cgo.md)). `debug` is
  the only build with the environment overrides and `KUBETAIL_FAULTS`; a test only it can pass
  carries `//go:build debug`, and no debug-tagged file is OS-specific but `oskeyring`'s and
  `ipc`'s host check.
  `tools/coverignore` merges the two profiles and applies the markers. Codecov merges the three
  OSes, so a `_windows.go` line is judged by the Windows upload.

## Checks

While working, from the repo root, on what the change reaches:

```sh
make vet-local-server test-local-server   # this platform alone
```

Before you push, from the repo root:

```sh
make generate-desktop   # after a change to proto/ or graph/schema.graphqls
make lint-local-server vet-local-server test-local-server cover-local-server
```

CI also runs `staticcheck-local-server`. The host and the webview read `proto/` and the GraphQL
schema, so a change to either also runs `make vet-desktop test-desktop`.
