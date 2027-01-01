# Persisted data

Everything Kubetail keeps across a restart, how each format is versioned, and what a build does with
a file a newer build wrote. Present tense, like a `CLAUDE.md`: this file states what is true now.
The policy and its reasons are in two ADRs: [each format carries its own version
stamp](adr/2026-10-29-each-persisted-format-carries-its-own-version-stamp.md), and [a shipped
schema changes only by a new migration](adr/2026-11-08-a-shipped-schema-changes-only-by-a-new-migration.md).

**A change to a persisted format updates its row here in the same commit.**

`desktop/v0.1.0` shipped every format: a build has to read it, and a schema change is the next
numbered migration.

## Policy

A downgrade is unsupported. Each format's own stamp is the enforcement: a build whose formats match
the files on disk opens them, whatever its version. There is no app-level marker and no app-level
migration step; every format migrates when it opens.

- **Durable**: user data. Carries a version and migrates forward from every shipped version. A
  file written by a newer Kubetail is refused with a message naming the file and both versions.
- **Preference**: a choice that is cheap to lose. A newer file is read, and a write keeps what
  this build does not know, so a dev build and a release can share it.
- **Disposable**: a store Kubetail rebuilds. A bad value reads as the default.

A migration is never removed: a user may skip releases.

### How a change ships

Each kind of change has one shape. The tests named here are what fails when it is skipped.

**A JSON object kept in a file or a keyring entry stamps its version as `schemaVersion`**, an
integer that starts at 1. A JSON column rides `app.db`'s version, and a `localStorage` value has
no stamp. `desktop/v0.1.0` to `v0.1.2` stamped Local-Server's objects `v`: `lib/schemaversion`
reads either name, and a write stamps `schemaVersion`.

- **A SQLite schema** (`app.db`, `kube/*.db`, `logs/*.db`): the next numbered `*.sql` in the
  store's `migrations/`, plus its SHA-256 line in the store's `shippedMigrations`. Every name
  in it follows [`schema-naming.md`](schema-naming.md). A shipped
  migration is never edited or removed: `TestAShippedMigrationIsNeverEdited` fails on a changed,
  added or missing file. `logs/*.db` is the exception until a release reads
  `<cache>/server/logs/`: its `0001_init.sql` is edited in place. The migration ships with a test that builds the previous schema from
  the frozen files, seeds it, migrates and reads the seed back. `kubestore`'s triggers name
  their tables, so rebuilding one drops the triggers first and recreates them after. A migration
  runs on the file in place, with no copy; the first `app.db` migration past `0001` waits for the
  backup in [#823](https://github.com/kstackhq/kstack/issues/823).
- **What a cluster cache derives from a body** (`kubestore`'s `writerVersion`): a bump reaches a
  row only when its object is written again or its kind is listed, and a kind that resumes from
  its cookie lists nothing. From `desktop/v0.1.0`, a bump ships with a `kube/*.db` migration that
  deletes the affected kinds' rows of `kind_cookies`, so each lists again at its next open.
  Before it, a dev cache is cleared.
- **A JSON column**: rides `app.db`'s version, so the change is an `app.db` migration using
  SQLite's JSON functions. A rewrite SQL cannot express has no path yet (below). A new key a
  row may lack, read as its zero value, needs none: no stored row changes.
- **A JSON column that carries its own version** (`chats.sandbox_json`,
  `agent_runs.sandbox_json`): a key renamed, retyped or
  newly required bumps its `schemaVersion`, and the reader keeps reading every version written. A
  capability added with a default bumps nothing. A version the build does not know reads as in the
  sandbox with every capability off, and the next set writes the record at the build's version. →
  [ADR](adr/2026-12-22-a-sandbox-is-one-stored-record-of-a-switch-and-its-capabilities.md).
- **A preference** (`desktop/settings.json`): a field's layout change bumps `schemaVersion` and upgrades
  in the reader. A file a build cannot parse reads as defaults and its next write replaces it, so
  a new choice for a setting is a new field, never a new value of an old one.
- **A disposable store**: no migration. A renamed `localStorage` key needs nothing; a renamed
  keyring entry deletes the old one.

### What cannot change yet

There is no app-level data migration: nothing runs on upgrade except each format's own
migrations, and a SQL migration changes tables only. So nothing can move, rename or remove a
path under `<data>` or `<cache>`, or rewrite a JSON column in Go. Until that exists:

- **The layout under `<data>` and `<cache>` only grows.** A new path needs nothing: its owner
  creates it, and this register gains a row. An existing path keeps its name and its root. The
  move of each component's files into its own subfolder ships with no migration, by decision
  ([ADR](adr/2026-12-14-each-component-keeps-its-files-in-a-subfolder-of-the-shared-roots.md)).
- **The data root never moves.** Transcripts name absolute paths no migration can rewrite.

Adding the mechanism is in [`TODO.md`](TODO.md), *Local-Server (Go)*.

## Where it lives

| Root | Resolved by | Holds |
| --- | --- | --- |
| `<data>` | Local-Server's `layout.Of`, made by `layout.ResolveFolders` | in `server/`, what a user would lose |
| `<cache>` | Local-Server's `layout.Of`, made by `layout.ResolveFolders` | in `server/`, the cluster and log caches |
| `<config>` | `paths.rs` `Folders::make` | in `desktop/`, `settings.json`; its top is reserved for a person's files, which no program writes |
| `<state>` | `paths.rs` `Folders::make` | in `desktop/`, the window state, the OS notifications' cursor and on Linux and Windows the webview profile; on Linux and Windows the logs, in `logs/` |
| OS keyring | service `<service>`: `Kubetail` (`Kubetail-<profile>` in debug, `Kubetail-dev` or `Kubetail-dev-<id>`; `KEYCHAIN_SERVICE` in `src-tauri/src/services/server/service.rs`, and a Local-Server run with `--dev` and no `--keychain-service`) | the Kubetail account's, the ChatGPT plan's and the Google account's refresh tokens, the OpenRouter connector's key, the AWS connector's session, the saved provider API keys. On macOS a release stores each value's bytes through Security.framework, as a login keychain item that trusts the signed server, identifier `kubetail-local-server`; a save replaces the item rather than update it. A debug build with cgo, and Linux and Windows, store it through go-keyring, which on macOS wraps it as `go-keyring-base64:<base64>` |
| Webview storage | the webview's profile: `<state>/desktop/webview` on Linux and Windows (`paths.rs` `webview_dir`), WKWebView's own under the bundle id on macOS | `localStorage` under `kubetail:*`, split by origin |

Each resolves through `paths.rs` `layout` and Local-Server's `layout.Of`, which `local-server/internal/app/layout/testdata/layouts.json` holds to one answer, and which give every kind its own folder on every platform:
none is another's, and none sits inside another's. On Linux that holds for the default XDG roots. An override can undo it: two roots set to one
directory give their kinds one `kubetail` folder, and a root set inside another's `kubetail` folder
puts its kind inside the other's. Each platform's folders are listed below. The
leaf is `kubetail` (`kubetail-<profile>` in debug) on Linux and `Kubetail` (`Kubetail-<profile>`) elsewhere,
the dev profile being `dev`, or `dev-<id>` for a worktree's `pnpm tauri:dev`. The
caches live under `<cache>` because the OS may reclaim that root; they are still durable, since they
hold history the cluster no longer has. The macOS `<config>` is `~/.config/kubetail` (`kubetail-<profile>`),
fixed there whatever `XDG_CONFIG_HOME` says. Each component writes only its own subfolder of
`<config>`, `<data>`, `<state>` and `<cache>`; `<logs>` and `<runtime>` are flat, their names
carrying the component. `make clean-desktop-data` clears a dev profile's `<data>`, `<cache>`,
`<config>` and `<state>`, with `<state>` its webview profile on Linux and Windows, on macOS and
Windows the app folder that holds them, and on macOS the logs. It deletes the dev build's own
folders alone, never a release's config. It refuses while any dev server runs, since on Unix every dev profile shares one runtime folder; on Windows, while this profile's does.

A dev build and a release never read each other's keyring entries or webview storage. The keyring
entries sit under different services. `localStorage` is per origin: a dev build loads
`http://localhost:<port>` (`devUrl` in `tauri.conf.json`, moved by `pnpm tauri:dev`), a release `tauri://localhost`
(`http://tauri.localhost` on Windows). On macOS the profile folder is shared, but its storage is
not. `make clean-desktop-data` leaves the macOS profile and the dev keyring entries alone.

`make uninstall-desktop` removes an installed release and every path below for a release, the
Unix `<runtime>` and the macOS profile included, and every keyring entry under `Kubetail`. It
deletes `<config>` whole, a person's files in it included, and on Linux a release's config in
both `$XDG_CONFIG_HOME/kubetail` and `~/.config/kubetail`. It leaves a dev build's folders and keyring entries alone, but on macOS
the profile it deletes is the dev build's too. Each folder is deleted whole, so a linked one is unlinked and what it leads to is kept. **A new persisted path is added to it too**: a path under a root's folder needs
nothing, and one outside is added to `UninstallPaths` in `local-server/scripts/internal/cleanup`.

### Every folder, by platform

A release build's paths; a dev build's leaf ends in `-dev`, or a worktree's in `-dev-<id>`. The server owns `server/` under the
data and cache folders and the runtime folder, and writes `server.log`; the desktop host owns
`desktop/` under the config and state folders, and the rest of the logs. The tree under each
server folder is the doc comment on `paths` in `local-server/internal/app/paths.go`. Every build
fences a release's config from the file tools and the sandbox, and makes it, empty, when it is
missing: a dev build can leave an empty `~/.config/kubetail` behind.

**Linux.** An XDG variable that is unset or relative reads as its default, shown here.

| Path | Kind | Holds |
| --- | --- | --- |
| `~/.local/share/kubetail/server/` | `<data>` | `server.lock`, `app.db`, `beehive.db`, `fingerprint-key.json`, `chats/`, `monitor/` |
| `~/.cache/kubetail/server/` | `<cache>` | `kube/`, `logs/` (the log cache), `kubectl/`, `tmp/` |
| `~/.config/kubetail/desktop/` | `<config>` | `settings.json` |
| `~/.local/state/kubetail/desktop/` | `<state>` | `window-state.json`, `os-notifications.json` |
| `~/.local/state/kubetail/logs/` | logs | `desktop.log`, `desktop-webview.log`, `server.log` |
| `~/.local/state/kubetail/desktop/webview/` | webview profile | `localStorage`, WebKitGTK's cache |
| `$XDG_RUNTIME_DIR/kubetail/`, else `/tmp/kubetail-<uid>/` | `<runtime>` | `server-<host pid>-<n>.sock`, `shell/`, `runs/` |

**macOS.**

| Path | Kind | Holds |
| --- | --- | --- |
| `~/Library/Application Support/Kubetail/data/server/` | `<data>` | `server.lock`, `app.db`, `beehive.db`, `fingerprint-key.json`, `chats/`, `monitor/` |
| `~/.config/kubetail/desktop/` | `<config>` | `settings.json` |
| `~/Library/Application Support/Kubetail/state/desktop/` | `<state>` | `window-state.json`, `os-notifications.json` |
| `~/Library/Caches/Kubetail/server/` | `<cache>` | `kube/`, `logs/` (the log cache), `kubectl/`, `tmp/` |
| `~/Library/Logs/Kubetail/` | logs | `desktop.log`, `desktop-webview.log`, `server.log` |
| `$TMPDIR/kubetail-<uid>/` | `<runtime>` | `server-<host pid>-<n>.sock`, `shell/`, `runs/` |
| WKWebView's own, under the bundle id `com.kubetail.desktop` | webview profile | `localStorage`; a dev build and a release share the folder, each origin its own storage; `make clean-desktop-data` leaves it and `make uninstall-desktop` deletes it |

**Windows.**

| Path | Kind | Holds |
| --- | --- | --- |
| `%LOCALAPPDATA%\Kubetail\data\server\` | `<data>` | `server.lock`, `app.db`, `beehive.db`, `fingerprint-key.json`, `chats\`, `monitor\` |
| `%LOCALAPPDATA%\Kubetail\cache\server\` | `<cache>` | `kube\`, `logs\` (the log cache), `kubectl\`, `tmp\` |
| `%LOCALAPPDATA%\Kubetail\state\desktop\` | `<state>` | `window-state.json`, `os-notifications.json` |
| `%LOCALAPPDATA%\Kubetail\state\logs\` | logs | `desktop.log`, `desktop-webview.log`, `server.log` |
| `%LOCALAPPDATA%\Kubetail\state\desktop\webview\` | webview profile | `localStorage`, in WebView2's `EBWebView\` |
| `%LOCALAPPDATA%\Kubetail\runtime\` | `<runtime>` | `shell\`, `runs\`; the IPC endpoint is the named pipe `\\.\pipe\kubetail-local-server-<host pid>-<n>` |
| `%APPDATA%\Kubetail\config\desktop\` | `<config>` | `settings.json` |

## Register

| Format | Where | Owner | Class | Version stamp | Forward path | Newer file | Pinned by |
| --- | --- | --- | --- | --- | --- | --- | --- |
| App DB | `<data>/server/app.db`; a memory's only identity is its `cluster_id`, NULL for a memory for every cluster; `chats.revision` counts the transactions that inserted or deleted a chat's messages or changed one of its switches, and `messages.commit_revision` is the revision a message was committed at; `chats.permission_mode` is a chat's permission mode by name, which its create names, and one Kubetail cannot use reads as read-only; `chats.sandbox_json` is the chat's sandbox record, its switch and its capabilities (`fullNetwork`, `aws`, `github`, `gcp`, `azure`), with a `schemaVersion` of its own (1); a record that lacks `fullNetwork` has it off and one that lacks a cloud platform's key has it on, and one Kubetail cannot use reads as in the sandbox with every capability off; `agent_runs.permission_mode` and `agent_runs.sandbox_json` are what a run works under, each read as the chat's is, and every insert names both; `agent_runs.revision` counts the sets of those two since the insert; `tool_calls.sandbox_json` is the sandbox a call ran in, NULL for a call no sandbox confined: a key for each capability the call was authorized (`fullNetwork`, `aws`, `github`, `gcp`, `azure`), not what its command used, none until it runs, its value `setting` for the capability of the run's record or `approved` for the call's own request, a cloud platform being one its run's sandbox allowed whose switch was on at the gate, with the sandbox record's `schemaVersion`; one Kubetail cannot use reads as confined with no capability; a run that leaves a side of the sandbox ends its waiting commands' `approvals.status` as `withdrawn`; `approvals.rule_id` is the allow rule an action ran under, and no foreign key, so a removed rule keeps its uses; `chats.provider`, `model` and `effort` are the chat's model, which a notice turn runs on | `internal/appdb` | durable | `sqlitemigrate` | SQL migrations | refused; Local-Server does not start and the start screen names the file | `appdb` `TestAShippedMigrationIsNeverEdited`, `TestOpenRefusesANewerFile`, `TestEveryFlagIsZeroOrOne`, `TestAtMostOneClusterIsTheDefault`, `TestMemoriesHangOffTheirClusterAndOutliveTheirChat`, `TestEachForeignKeysChildrenAreFoundByIndex`, `TestAToolCallsSandboxIsNullOrAnObject`, `agent/chat` `TestACallsRecordIsWrittenWholeAndReadBack`, `TestACallsRecordKubetailCannotUseIsConfinedWithNothing`, `TestACallsRecordKeepsThePlatformsItsGateFixed`, `TestASendAddsOneToTheChatsRevision`, `TestEachSwitchMovesTheChatsRevision`, `TestAPermissionModeKubetailCannotUseIsReadOnly`, `TestSend_CreateStoresModel`, `TestSetSandbox_WritesTheRecordWhole`, `TestTheChatListAndTheStartupSweepsAreServedByIndexes`, `TestARecordedActionStoresTheRuleThatAllowedIt`, `TestAnApprovalStoresTheRuleItsAnswerWrote`; the message: `TestANewerAppDBFailsTheBuildNamingTheVersions`, `TestRunFailsWhenTheAppCannotBeComposed`, `wait_ready_returns_the_servers_reason` |
| App DB JSON columns | `app.db`: message content blocks, server-tool counts, tool-call input and error, `ActionRequest` (its `cloud` optional; its action's keys `principal`, `target`, `scope`, `accountName`, `service`, `operation`, `resource`, `name`, `accessLevel` by name, `confined`, `once`, `spans`, `summary` and `dryRun`), watch result | `agent/chat`, `tools` | durable | rides `app.db`'s | an `app.db` migration | with `app.db` | `TestTheSettingsTablesHoldWhatTheirChecksAllow`, `TestACloudRequestRoundTripsAsJSON`, `TestClusterWritesReadOldRowsTheSame` |
| Control-plane store | `<data>/server/beehive.db` | `github.com/amorey/beehive/sqlite` | durable | beehive's own runner | beehive's migrations, taken by a module bump | refused; Local-Server does not start and the start screen names the file | beehive's `internal/sqlitemigrate` tests; the message: `TestANewerBeehiveDBFailsTheServiceSayingSo`, `TestRunFailsWhenTheAppCannotBeComposed`, `wait_ready_returns_the_servers_reason` |
| Fingerprint key | `<data>/server/fingerprint-key.json`: `{"schemaVersion":1,"key"}`, the key 32 bytes in base64, owner-only on Unix; on Windows the folder's ACL | `services/cluster/fingerprintkey.go` | disposable (a new key is made; each redacted row reads as changed at its next relist, and a value has two fingerprints until then) | `schemaVersion` 1, or the `v` 1 of `desktop/v0.1.2` and earlier | a renamed file deletes the old one | a newer version, a file past 4 KiB and a path that is not a regular file are left in place and the caches store `[redacted]`; one that does not parse is replaced; on Unix an existing one is made owner-only before its key is used | `TestAStartWithNoFingerprintKeyFileMakesAndSavesOne`, `TestTheNextStartReadsTheSameFingerprintKey`, `TestAFingerprintKeyFileThatDoesNotParseIsReplaced`, `TestAFingerprintKeyFileOfANewerVersionIsLeft`, `TestAFingerprintKeyFilePastTheLimitIsLeft`, `TestAFingerprintKeyPathThatIsNotARegularFileIsLeft`, `TestAFingerprintKeyFileOthersCanReadIsMadeOwnerOnly`, `TestAFingerprintKeyFileStampedVIsRead` |
| Chat and monitor directories | `<data>/server/chats/<chat id>/`, `<data>/server/monitor/<cluster id>/`: `results/`, `tasks/`, `workspace/`, `toolhome/` (each tool's caches and configuration, `gcloud`'s among them) | `agent/chat`, `tools` | durable | none | none yet: the layout only grows and the root never moves (*What cannot change yet*) | a path this build does not know is left alone | — |
| Cluster cache | `<cache>/server/kube/<cache id>.g<generation>.db` | `kubestore` | durable | `sqlitemigrate` | SQL migrations | refused; the cache reports `StoreFailed` with the message and the rest of the app runs | `kubestore` `TestAShippedMigrationIsNeverEdited`, `TestOpenRefusesANewerFile`, `TestTheEventsAreIndexedByInvolvedNamespace`, `TestTheEventsAreIndexedByInvolvedObject`, `TestAnObjectsLatestEventsMergeTheTwoKindNamespaceNameIndexes`, `TestAClearSearchesDeletedObjectsByKind`, the deletes log's key: `TestTheDeletesCursorReadsAreServedByTheKey`, `TestTheDeletesTrimPositionScansInKeyOrder` and `TestAPageCarryingAUIDTwiceLogsItsDepartureOnce`; the positions in typed tables, `cluster_seq`, `deletes_trimmed` and `kind_cookies`: `TestTheCounterIsOneRow`, `TestATrimNeverLowersAKindsTrimmedThrough` and `TestTheAllKeyTablesHaveNoRowid`; the columns that point at an object: `TestAColumnThatPointsAtAnObjectIsNamedForIt` and `TestOnlyATableOfObjectsHasAUIDColumn`; the write's resourceVersion on each history and deleted row: `TestEachHistoryRowCarriesItsWritesResourceVersion`, `TestASpecChangeCarriesItsWritesResourceVersion` and `TestADeletedObjectCarriesItsDeletesResourceVersion`; the fingerprints' `TestAnUnchangedSecretRelistedUnderItsKeyIsOnlyTouched` and `TestARelistUnderANewKeyRewritesTheFingerprintsAndMovesTheStamps`; the histories' `TestEachHistoryOrdersItsRowsByTheirWrites`, `TestADeletedObjectKeepsItsHistory`, `TestClearKindTakesEverythingOfTheKind`, `TestAnObjectThatComesBackStartsAgain`, `TestAPodAnOlderBuildWroteGainsItsRunningImageWithoutARow`, `TestAWatchDeleteConfirmsAPrune`, `TestTheAgeLimitTakesADeletedObjectWithItsHistory`, `TestTheCountLimitKeepsTheNewestDeletedObjects`, `TestTheAgeLimitKeepsTheNewestRowOfEachHistory`, `TestTheRowLimitKeepsTheNewestRowsOfEachHistory`, `TestTheLimitsKeepTheNewestRowByPositionNotTime`, and for `spec_changes` `TestTheUpsertWritesTheSpecHash`, `TestSpecChangesGoAsAHistoryDoes`, `TestTheAgeLimitTakesEveryOldSpecChange` and `TestTheRowLimitKeepsEachObjectsNewestSpecChanges`; the deleted events' `TestAWatchDeleteKeepsTheEvent`, `TestARelistPruneKeepsEachEventItRemoves`, `TestAnEventThatComesBackIsLiveAgain`, `TestClearingTheEventsKindTakesTheDeletedEvents`, and their limits' `TestTheAgeLimitTakesAnOldDeletedEvent`, `TestEachCapKeepsItsNewestDeletedEvents` and `TestACapTrimsOnePruneToItsHighestUIDs`; the dashboard's columns: `TestAStoredObjectCarriesItsKindsStatus`, `TestAWriteThatKeepsTheVerdictKeepsItsFirstSeenAt`, `TestAnObjectIsFirstSeenDeletingAtTheWriteThatShowsIt`, `TestAnOwnerRefCarriesTheOwnersGroupAndKind`, `TestAnEventKeepsItsObjectsGroup`, `TestNoViewShowsAnOwnersGroupOrKind` and `TestTheObjectsViewShowsEachObjectsStatus`; a pod's retry and its `status_expires_at`: `TestARetryWithNoProbeRecoversWithNoUpdate` and `TestTheJanitorRereadsAStatusWhenItExpiresAndAtOpen`; each container's status and its retry: `TestEachContainerRowStoresItsStatus`, `TestTwoContainersRestartingTogetherRecoverEachOnItsOwn` and, for `retry_first_seen_at`, `TestAWriteAfterADeadlineReadsAsTheRereadWould`; each container's last run's `last_started_at` and `last_finished_at`, `NULL` for a time not reported or the epoch: `TestAContainersRowCarriesItsLastRunsTimes` and `TestALastRunsTimesAreReadInMillis`; `kubesync` `TestArmReportsAStoreThatWillNotOpen` (any open failure reaches `StoreFailed`) |
| Cluster cache `raw_json` | `kube/*.db` `objects.raw_json` | `kubestore/rawcodec.go` | durable | first byte (zlib `0x78`, JSON `{`) | a `kube/*.db` migration | with `kube/*.db` | `rawcodec_test.go` |
| Log cache | `<cache>/server/logs/<cache id>.db` | `logstore` | durable | `sqlitemigrate` | SQL migrations | refused; `OpenOrCreate` returns the error to the caller | `logstore` `TestAShippedMigrationIsNeverEdited`, `TestOpenOrCreateRefusesANewerFile`, `TestEveryFlagIsZeroOrOne` |
| Desktop settings | `<config>/desktop/settings.json`: `colorSchemePreference`, and `onboardingCompleted`, `true` once the first-launch onboarding is finished or skipped (absent, a main window shows it) | `src-tauri/src/desktop_settings.rs` | preference | `schemaVersion` 1 | none | read; a write drops unknown fields and stamps 1 (accepted gap, ADR; [#824](https://github.com/kstackhq/kstack/issues/824)) | `update_stamps_current_version`, `onboarding_completed_round_trips`, `a_patch_leaves_the_other_fields_alone` |
| OS notifications' cursor | `<state>/desktop/os-notifications.json`: `handledSeq`, the highest `os_notification_deliveries.seq` the host has handled, shown or not, so a launch shows what was queued while the app was closed or quitting; `make clean-desktop-data` deletes the dev build's | `src-tauri/src/os_notifications/handled.rs` | disposable (the next launch shows nothing created before it) | `schemaVersion` 1 | none yet | unknown versions and invalid files are ignored, and the next write replaces them | `the_file_is_stamped_with_its_schema_version`, `a_missing_corrupt_negative_or_unknown_file_reads_as_nothing_stored` |
| Window state | `<state>/desktop/window-state.json`: the main window's logical frame and `maximized`, and the log windows' last `width` and `height`; `make clean-desktop-data` deletes a dev profile's | `src-tauri/src/window_state.rs` | disposable (windows open at their default sizes) | `schemaVersion` 2 | version 1 is read as is, with no log size | unknown versions and invalid files are ignored, and the next write replaces them; a write keeps the other entry of a file it can read | `the_file_is_stamped_with_its_schema_version`, `a_version_one_main_frame_survives_a_log_size_write`, `each_entry_survives_a_write_of_the_other` |
| Rewound request keys | `app.db` `rewound_requests`, the request key of each question a rewind (`chatResend`) deleted, with its chat; deleted with the chat, after which a retry under the key is a fresh send | `internal/appdb`, `agent/chat` | durable | rides `app.db`'s | an `app.db` migration | with `app.db` | `TestTheCallTablesCascadeOffTheRun`, `TestARetryOfARewoundSendDoesNotRunAgain` |
| OAuth connections | `app.db` `oauth_connections`, a row per provider signed in to with OAuth: issued client id (NULL for a fixed client), subject, email, name, the session id its keyring entry must name; `provider_data_json` is one provider's own JSON (ChatGPT: `{"hostID"}`); no token | `internal/appdb`, `services/connectors/internal/oauthconn/registration.go` | durable | rides `app.db`'s | an `app.db` migration | with `app.db` | `TestTheOAuthConnectionsHoldOneRowPerProvider`, `TestARegistrationRoundTrips`, `TestARegistrationLeavesOtherProvidersAlone` |
| Monitor targets and incidents | `app.db` `monitor_targets`, a row per thing an integration lists (`integration`, its `key`, `label`, the switch `is_enabled` on by default, `generation`, `current_uid`, `unknown_signals_json` as a JSON object of signal to code, `last_read_at`); `incidents`, a target under one UID, a subject and a signal (`subject_attributes_json` a JSON object of strings, `alerted_at` the ms it raised its alert; its newest triage: `triage_state` none, queued, done or failed, `triage_request_id` while queued, `triage_run_id` its `agent_runs` row, set NULL when the run goes, `triage_verdict` attention or dismiss once done, `triage_error` one of the monitor's codes once failed, `triage_trigger` manual or automatic once asked for), gone with its target; `monitor_triage_starts`, a row per automatic triage whose run was inserted (`target_id`, `started_at`), trimmed past the hour, gone with its target; `incident_occurrences`, ordered by `seq` from 1, the newest 100 kept, `detail_json` a JSON object of strings. A Kubernetes target's `key` is its cluster's id: an incident reaches its cluster through `monitor_targets.integration = 'kubernetes'` and `clusters.id = key` (`kubesignals.ClusterID`). Kubernetes attribute keys: `apiGroup`, `kind`, `namespace`, `name`; detail keys: `crash_loop` `pod`, `container`, `node`, `image`, `restarts`, `lastReason`, `lastExitCode`, `pods`; `image_pull` `pod`, `container`, `node`, `image`, `reason`, `pods`; `pod_pending` `pod`, `node`, `reason`, `message`, `pods`; `node_not_ready` `status`, `reason`, `message`; `replicas_unavailable` `ready`, `desired`; `rollout_stalled` `ready`, `desired`, `updated`; `failing` and `pending` `kind`, `namespace`, `name`, `reason`, `objects` | `internal/appdb`, `agent/monitor`, `agent/monitor/kubesignals` | durable | rides `app.db`'s | an `app.db` migration; a new integration, signal or key needs none | with `app.db`; a target whose integration this build lacks is kept, never read and never deleted; a signal this build lacks still draws from its row | `TestTheMonitorTablesHoldWhatTheirChecksAllow`, `TestACommitStoresTheFoldAndNotifiesWhatMoved`, `TestAnIncidentKeepsItsNewest100Occurrences`, `TestATargetOfAnIntegrationTheBuildLacksIsLeftAlone`, `TestACrashLoopIsTheTopControllers`, `TestAnIncidentAlertsAtTheOccurrenceThatOpensIt`, `TestAStrandedTriageIsFailedAtStart`, `TestTheSeventhAutomaticTriageOfAnHourTakesNoRun` |
| Notifications | `app.db` `notifications`, a row per event a producer reports (`category`, `event_type`, `event_key` unique, `severity` critical, warning or info, `title`, `body`, `source_type` and `source_id` both set or both NULL, `cluster_id` the cluster it belongs to or NULL, `labels_json` a JSON object of strings, `destination_json` a JSON object naming where a press goes or NULL, `occurred_at`, `created_at`, `read_at` set once), at most 1,000, the read ones first, then the oldest, deleted as one arrives past that, and a read one deleted `notifications.retention_days` after its `read_at`; `os_notification_deliveries`, a row per notification queued for the OS (`seq` `AUTOINCREMENT`, so a deleted one's is never given again, `notification_id` unique), gone with its notification | `internal/appdb`, `services/notifications`, `agent/monitor` | durable | rides `app.db`'s | an `app.db` migration; a new producer, category, event type or destination type needs none | with `app.db`; a row is readable without its source | `TestTheNotificationTablesHoldWhatTheirChecksAllow`, `TestInsertWritesTheNotificationAndItsDelivery`, `TestTheTableNeverHoldsMoreThanTheCap`, `TestTheSweepDeletesWhatWasReadPastTheRetention`, `TestAnIncidentThatAlertsAddsOneNotification`, `TestANotificationKeepsItsCluster`, `TestAnIncidentsNotificationNamesItsTargetsCluster` |
| User's variables | `app.db` `env_vars`, a row per variable: name, value, target (sandbox, outside or both) and an optional cluster, in the order added; `tool_calls.environment_json`, the variables a command outside the sandbox was shown, NULL on every other call | `internal/appdb`, `services/envvars`, `agent/chat` | durable | rides `app.db`'s | an `app.db` migration | with `app.db`; a row the check refuses is listed with its reason and given to no command | `TestTheUsersVariablesHoldOneNamePerScope`, `TestARefusedRowIsListedWithItsReasonAndGivenToNoCommand` |
| Single-value settings | `app.db` `settings`, a row per setting and scope the user has set: a dotted `key` (`sandbox.<platform>.enabled`, `sandbox.path`, `sandbox.defaults.enabled` and `sandbox.defaults.capabilities.<capability>` where a new chat's sandbox starts, `sandbox.defaults.revision` for every cluster an integer that each write of a default in any scope raises, `tools.<name>.enabled`, `model_providers.<id>.enabled`, `monitoring.triage.model` a JSON object of `providerID`, `modelID` and `effort`, `notifications.os.enabled`, `notifications.retention_days` an integer from 1 to 365, `timestamps.timezone` an IANA zone name or `system`, `timestamps.format`, `timestamps.precision` 0, 3, 6 or 9), an optional cluster (NULL for every cluster; a cluster's goes with it), a `value` that is an integer, text, or NULL for the default chosen, and `created_at`, `updated_at`; no row is the default, and a row is never deleted but with its cluster | `internal/appdb`, `services/settings`, `services/toolsettings`, `services/providercredentials`, `services/notifications`, `agent/chat`, `agent/monitor` | durable | rides `app.db`'s | an `app.db` migration for the table; a new setting is an entry in `services/settings` and needs none | with `app.db`; a value Kubetail cannot use reads as its entry's strictest value (a switch, a tool or a provider off) or its default, logged by key alone; a `PATH` it cannot use is listed with its refusal and starts no run; a row whose key no entry has is kept and ignored; a failed read is an error | `TestTheSettingsTablesHoldWhatTheirChecksAllow`, `TestASettingKubetailCannotUseReadsItsStrictestOrDefault`, `TestASettingReadThatFailsIsAnError`, `TestASwitchValueKubetailCannotUseIsOff`, `TestASandboxDefaultKubetailCannotUseIsConfined`, `TestASandboxDefaultsRevisionKubetailCannotUseReadsAsNone`, `TestARowKubetailCannotUseTurnsItsToolOff`, `TestAProviderValueKubetailCannotUseIsOff`, `TestARefusedPathSettingIsReadWithItsRefusal`, `TestAPathSettingThatIsNotTextIsReadWithItsRefusal`, `TestSetWritesOneRowPerToolAndKeepsIt`, `TestRowsOutsideTheListAreIgnored`, `TestAnAlwaysOnToolStaysOn`, `TestAMonitoringTriageModelKubetailCannotUseIsUnset`, `TestANotificationSettingKubetailCannotUseIsTheStrictest`, `TestAStoredTimestampSettingKubetailCannotUseReadsAsItsDefault` |
| Permission rules | `app.db` `permission_rules`, a row per rule: effect, access level, principal and target by name or `*`, and the scope, service, operation and resource patterns, with `created_at` and `updated_at` (an edit keeps the id and moves `updated_at` alone); an always rule with `chat_id` NULL, a chat's with it set, gone with the chat; a Kubernetes rule whose scope is a cluster's id or starts with it and `/` goes with the cluster (a trigger on `clusters`) | `internal/appdb`, `services/settings`, `agent/chat` | durable | rides `app.db`'s | an `app.db` migration | with `app.db`; the schema enumerates nothing, `settings.CheckRule` refuses on write what Go cannot apply, and a stored row it refuses reads as a refusal of every write and data read, logged by id | `TestTheSettingsTablesHoldWhatTheirChecksAllow`, `TestTheGoCheckRefusesWhatNoRuleMayHold`, `TestARowGoCannotReadDenies`, `TestARuleRoundTripsThroughItsRow`, `TestAnAlwaysRuleIsEditedInPlace`, `TestAChatsRuleRoundTripsThroughItsRow` |
| Permission modes | `app.db` `permission_modes`, a row per target and account (`*` for the target's default): the mode by name and `created_at`, `updated_at`; a Kubernetes account's row goes with its cluster (the same trigger), a cloud account's stays until the user clears it | `internal/appdb`, `services/settings` | durable | rides `app.db`'s | an `app.db` migration | with `app.db`; a mode Kubetail cannot use reads as read-only; a failed read is an error, which a decision reads as read-only | `TestTheSettingsTablesHoldWhatTheirChecksAllow`, `TestAModeIsItsAccountsThenItsTargetsThenManual`, `TestAModeKubetailCannotUseIsReadOnly` |
| Folder grants | `app.db` `folder_grants`, a row per granted folder, absolute and resolved, with its access (`read` or `write`); one per folder in each place: every cluster (`chat_id` and `cluster_id` NULL), a cluster (`cluster_id`, gone with its record) or a chat (`chat_id`, gone with the chat), never both | `internal/appdb`, `services/foldergrants` | durable | rides `app.db`'s | an `app.db` migration | with `app.db`; a grant that fails its check on read is listed with its refusal and given to no run | `TestTheSettingsTablesHoldWhatTheirChecksAllow`, `TestAGrantInTheSamePlaceChangesItsAccess`, `TestARunTakesNoGrantThatFailsItsCheckNow` |
| The login shell's last `PATH` | `app.db` `shell_path`, one row (`id` 1) once a read of the shell answered: its `PATH`, joined by `:` | `internal/appdb`, `services/settings` | durable | rides `app.db`'s | an `app.db` migration | with `app.db`; a copy every run checks again, so no row is refused; a failed read is an error | `TestTheSettingsTablesHoldWhatTheirChecksAllow`, `TestTheShellPathRow`, `TestTheShellsPathOutlivesARestart` |
| Registered executables | `app.db` `executables`, a row per program the user asked the probe to check: its `name`, `invocation` and `created_at`, read in the order added | `internal/appdb`, `services/settings` | durable | rides `app.db`'s | an `app.db` migration | with `app.db`; a row `CheckExecutable` refuses is listed with its refusal and never probed, and a failed read is an error | `TestTheSettingsTablesHoldWhatTheirChecksAllow`, `TestARefusedExecutableIsListedWithItsReason` |
| OAuth refresh tokens | OS keyring, service `<service>`, account `<provider>-refresh-token` (`chatgpt-refresh-token`, `kubetail-cloud-refresh-token`, `google-refresh-token`): `{"schemaVersion":1,"token","session"}` | `services/connectors/internal/oauthconn/keyring.go` | disposable (sign in again) | `schemaVersion` 1, or the `v` 1 of `desktop/v0.1.2` and earlier | a renamed entry deletes the old one | read as no session and deleted | `TestNewRestoresWhatTheStoresHold` |
| OpenRouter key | OS keyring, service `<service>`, account `openrouter-api-key`: `{"schemaVersion":1,"key"}` | `services/connectors/openrouter/keyring.go` | disposable (connect again; the old key stays live on OpenRouter) | `schemaVersion` 1, or the `v` 1 of `desktop/v0.1.2` and earlier | a renamed entry deletes the old one | a newer version is left in place; one that does not parse is deleted | `TestNewRestoresWhatTheKeyringHolds`, `TestANewerEntryIsLeft`, `TestAnEntryStampedVIsRestored` |
| Saved provider keys | OS keyring, service `<service>`, account `<id>-api-key` per keyed provider (`openrouter-saved-api-key` for OpenRouter): `{"schemaVersion":1,"key"}` | `services/providercredentials/keyring.go` | disposable (save again; the key stays live at its vendor) | `schemaVersion` 1, or the `v` 1 of `desktop/v0.1.2` and earlier | a renamed entry deletes the old one | a newer version is left in place; one that does not parse is deleted | `TestTheAccountNames`, `TestNewRestoresWhatTheKeyringHolds`, `TestANewerEntryIsLeft`, `TestAnEntryStampedVIsRestored` |
| AWS session | OS keyring, service `<service>`, account `aws-session`: `{"schemaVersion":1,"refresh","dpopKey","arn"}` | `services/connectors/aws/keyring.go` | disposable (connect again; the old session stays valid at AWS until it expires) | `schemaVersion` 1, or the `v` 1 of `desktop/v0.1.2` and earlier | a renamed entry deletes the old one | a newer version is left in place; one this build cannot use is deleted | `TestAnEntryReadsBackAsItWasSaved`, `TestANewerKubetailsEntryIsLeft`, `TestAnEntryThisBuildCannotUseIsDeleted`, `TestAnEntryStampedVIsRestored` |
| GitHub token | OS keyring, service `<service>`, account `github-token`: `{"schemaVersion":1,"token","login"}` | `services/connectors/github/keyring.go` | disposable (connect again; the old token stays authorized on GitHub) | `schemaVersion` 1, or the `v` 1 of `desktop/v0.1.2` and earlier | a renamed entry deletes the old one | a newer version is left in place; one that does not parse is deleted | `TestNewRestoresWhatTheKeyringHolds`, `TestANewerEntryIsLeft`, `TestAnEntryStampedVIsRestored` |
| Pane state | `localStorage` `kubetail:sidebar-open`, `kubetail:sidebar-width`, the right sidebar's per-mode open and width, `kubetail:log-viewer-wrap`, the log viewer's filter sidebar's `kubetail:log-viewer-filter-sidebar` and `kubetail:log-viewer-filter-sidebar-width`, the dashboard nav's `kubetail:dashboard-nav-open:<section>/<group>`, the Events list's `kubetail:dashboard-events-list-width`, the kind pages' list's `kubetail:dashboard-objects-list-width`, chat mode's Running dock's `kubetail:chat-running-height`, `kubetail:chatgpt-plan-confirmed` (the ChatGPT plan's first confirmation was seen) | `src/lib/persisted-flag.ts`, `persisted-size.ts`, `chatgpt-plan-confirm.ts` | disposable | none | a bad value reads as the default | — | `persisted-*.test.ts`, `chatgpt-plan-confirm.test.tsx` |
| Log-viewer columns | `localStorage` `kubetail:log-viewer-columns`: `order` (every column but `Message`, in the order drawn) and `shown` (those on); `Message` is always on and last | `log-viewer/columns.ts` | disposable | none | unknown names and repeats dropped, a column missing from `order` goes last, bad JSON or a missing part reads as the default; a bare list, as kept before, is the shown columns in their order, the rest hidden after them | — | `columns.test.ts` |
| Dismissed update | `localStorage` `kubetail:update-dismissed-<version>`: a key, of any value, per version whose update notice the user dismissed, as the host sent it | `src/lib/update-offer.ts` | disposable | none | a version with no key shows the notice | — | `update-offer.test.ts` |
| Timestamp settings | `localStorage` `kubetail:timestamp-settings`: the last `timestampSettingsStateWatch` frame's `timezone`, `format` and `precision`, which a window draws its times in until its own first frame | `src/lib/timestamp-settings.tsx` | disposable | none | a bad value, a zone not `UTC`, `system` or a place's name, an unknown format or a precision not 0, 3, 6 or 9 reads as no cache, and times draw in the defaults until the first frame | — | `timestamp-settings.test.tsx` |
| Table columns | `localStorage` `kubetail:table-columns:<apiVersion>/<resource>`, one per kind: `shown` (column key → shown) and `order` (column keys) | `src/lib/table-columns.ts` | disposable | none | a part of the wrong shape reads as no choices; an unknown key is ignored | — | `table-columns.test.tsx` |

## Not persisted formats

Kept on disk but never read back as a format, or not kept across a restart:

- **Logs**: the host's and the server's text logs, in `<state>/logs` on Linux. Appended, never parsed.
- **`<cache>/server/kubectl/`**: kubectl's own cache, in kubectl's format.
- **`<cache>/server/tmp/`, `<runtime>/`**: a run's scratch, swept at start.
- **`sessionStorage`** `kubetail:history-forward-ceiling`, `kubetail:chatgpt-plan-pending` (a sign-in
  this window started awaits the plan's confirmation), `kubetail:desktop-settings` (the host's copy of
  `desktop/settings.json` for a reload's first paint), `kubetail:dashboard-chat-tabs` (the dashboard
  chat's open tabs): one window session.
- **Provider API keys from the environment**: passed in at launch (`cfg.LLMKeys`), never written.
  A key saved from the Providers pane is the *Saved provider keys* row.
- **Provider payloads** inside the message blocks: a cache the provider may invalidate. A payload
  replays only to the provider and dialect its run recorded; any other target is sent Kubetail's
  fields alone. Kubetail's own block format is what migrates.

## Releasing

A release owes this register nothing by itself: every format migrates when it opens. The
updater's restart waits for the old Local-Server to exit before the new one migrates:
`stop_for_install` runs before the restart is requested, and on Windows before the installer
(`src-tauri/src/updater/CLAUDE.md`, *The install*).
