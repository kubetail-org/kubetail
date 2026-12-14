# Cluster data and the caches

[← Security model](../security-model.md)

The Local Server mirrors each cluster into a SQLite cache on disk, and this page covers what goes into those files and what bounds them. Secret values are redacted at write time, each replaced by a keyed fingerprint under the install's key, or by `[redacted]` without one; a credential field the redactor cannot parse is dropped, and server noise is stripped before storage. The caches and `app.db` are left unencrypted, protected by file mode or ACL; disk encryption is an operator responsibility. A cache has a size ceiling, and every non-watch Kubernetes request carries an idle-read bound. A retention policy, a gesture before a kubeconfig `exec` plugin runs, and budgets on the work an operation causes are not built.

## Protections

| ID | Protection | Status | Residual |
| --- | --- | --- | --- |
| DATA-1 | Secret values are redacted at write time, keyed off the body's own group and kind: each is replaced by a keyed fingerprint, or by `[redacted]` with no key. No value reaches any table of the cache file. | **Enforced** | Equal values get equal fingerprints in every cluster's cache: whoever holds the file learns which are equal, and with the key can test guesses. See the [ADR](../../../../local-server/docs/adr/2026-11-30-store-a-keyed-fingerprint-of-each-redacted-value.md). |
| DATA-2 | `managedFields` and the last-applied annotation are stripped before storage. | **Enforced** | — |
| DATA-3 | A credential field the redactor cannot parse is dropped, not stored. | **Enforced** | — |
| DATA-4 | The redaction table is chosen from the body, not from how the object was addressed. | **Enforced** | — |
| DATA-5 | Every non-watch Kubernetes request carries an idle-read bound. | **Enforced** | — |
| DATA-6 | Cache contents are left unencrypted, protected by file mode/ACL. Disk encryption is an operator responsibility. | **By decision** | — |
| DATA-7 | `app.db` holds chat text in the clear, protected by the same file mode. Sign-out does not clear it. | **By decision** | A user can paste anything from a cluster into a chat, and nothing deletes old chats. |
| DATA-8 | `app.db` holds the name of every kube-context the importer has seen, in the `clusters` table. A context that left the file keeps its row. | **By decision** | — |
| DATA-9 | A cache has a size ceiling on the pages it has in use: the janitor judges each sweep and publishes the edge. Once no reader pins its write-ahead log, a sweep that finds the log past 16 MiB or larger than the database truncates it, and a write that reuses the log after a checkpoint that moved all of it cuts it to 16 MiB. | **Built** | Soft by one sweep interval. The write-ahead log is not counted, and 16 MiB is not a bound on it: while a reader on an older snapshot pins the log, later commits can grow it past 16 MiB, and a large write can grow it past 16 MiB again right after a cut. A sweep leaves a log of 16 MiB or less that is no larger than the database. |
| DATA-10 | The cache pass stops the sync of a cache over its size ceiling and says why. | **Built** | Soft by one sweep interval, and a stopped cache stays stopped until the user clears it. |
| DATA-11 | A history sweep removes a Kubernetes event the cache saw deleted (`deleted_events`) once 30 days have passed since the cache saw it go, or once it falls outside the newest 50,000 `Warning` events or 100,000 others. A live event stays as long as the cluster keeps it. | **Built** | An event's message, which nothing redacts, stays queryable for weeks rather than about an hour. The cache can see a delete long after the cluster made it, after a gap, and between sweeps, hourly while the cache is open, a row can pass its limits; a cache never opened again keeps its deleted events (DATA-12). A removed row's bytes stay in the file until SQLite reuses or vacuums its pages. |
| DATA-12 | A retention policy, so a cache stops outliving the user's interest in its cluster. | **Not built** | — |
| DATA-13 | A gesture before a kubeconfig `exec` plugin runs. | **Not built** | Every imported context is dialled, so a kubeconfig write runs the plugin it names. |
| DATA-14 | Query cost, concurrency, fan-out and total-disk budgets. | **Not built** | The outer request-size and timeout bounds are not budgets on the work an operation causes. |
| DATA-15 | The fingerprint key stays in its file under `<data>`, owner-only on Unix and behind the profile folder's ACL on Windows, and in memory. No cache file, column or log line holds it. | **Enforced** | A reader of the whole disk, or of a backup holding both `<data>` and `<cache>`, has the key with the fingerprints. |

## Evidence

### DATA-1

- **Where:** `local-server/internal/services/cluster/internal/kubestore/objects.go`
- `TestProjectRedactsSecretValues`, `TestProjectRedactsOnlyCoreSecrets` — Secret values are redacted at write time, keyed off the body's own group and kind.
- `TestNoRedactedValueReachesTheCacheFile` — no column of any table holds a value, with every body inflated, after a write, a change and a delete.
- `TestAFingerprintIsTheKeyedHashOfTheValueAlone`, `TestSanitizeFingerprintsEachSecretValueKeepingItsKey`, `TestSanitizeWithNoFingerprinterStoresTheBareMark` — a value becomes its fingerprint, or the bare mark with no key.
- **Records:** [a keyed fingerprint of each redacted value](../../../../local-server/docs/adr/2026-11-30-store-a-keyed-fingerprint-of-each-redacted-value.md), [security record](../security/2026-11-30-fingerprints-of-redacted-values.md)

### DATA-2

- **Where:** `local-server/internal/services/cluster/internal/kubestore/objects.go`
- `TestProjectStripsServerNoise` — `managedFields` and the last-applied annotation are stripped.

### DATA-3

- **Where:** `local-server/internal/services/cluster/internal/kubestore/objects.go`
- `TestSanitizeDropsASecretWhoseDataIsNotAMap`, `TestSanitizeDropsAPasswordThatIsNotAString` — a credential field the redactor cannot parse is dropped.
- `TestNestedReadsDistinguishAnAbsentPathFromAnUnreadableOne` — pins the err branch the discrimination rests on.

### DATA-4

- **Where:** `local-server/internal/services/cluster/internal/kubestore/objects.go`
- `TestSanitizeRedactsByTheBodysOwnGroupAndKind` — pins that the table is chosen from the body, not from how the object was addressed.

### DATA-5

- **Where:** `local-server/internal/services/cluster/internal/kubeconn/idletimeout.go`
- `TestNewConnectionBoundsItsNonWatchReads` — pins the wrapper onto every connection.
- `TestIdleTimeoutCancelsAStalledBody`, `TestIdleTimeoutCancelsAStallBeforeHeaders`, `TestIdleTimeoutLetsASlowButStreamingBodyFinish`, `TestIdleTimeoutExemptsAWatch`, `TestIdleTimeoutLeavesACallersCancelAlone` — the behaviour either side of the wrapper.

### DATA-6

- **Where:** `local-server/internal/services/cluster/internal/kubestore/manager.go`, `local-server/internal/lib/sqlitepool`
- **Records:** [the cache is ordinary application data](../../../../local-server/docs/adr/2026-09-02-the-cache-is-ordinary-application-data.md)

### DATA-7

- **Where:** `local-server/internal/agent/chat`, `local-server/internal/lib/sqlitepool`
- **Records:** [chats live in `app.db`](../../../../local-server/docs/adr/2026-09-10-chats-live-in-app-db.md)
- `TestOpenWriterFilesAreOwnerOnly` — the file is owner-only like every other SQLite file we open.
- Note: a user can paste anything from a cluster into a chat, and the fake provider is enough to make that worth doing.
- Note: nothing deletes old chats.
- Note: the egress question is the real provider's, not this row's.

### DATA-8

- **Where:** `local-server/internal/services/cluster/clusterrows.go`, `local-server/internal/appdb/migrations/0001_init.sql`
- **Records:** [a cluster is a row in `app.db`](../adr/2026-09-16-clusters-are-rows-mirrored-into-beehive.md)
- Note: a context name is not a credential. The kubeconfig resolves those.
- Note: the file is owner-only like every other SQLite file we open.

### DATA-9

- **Where:** `local-server/internal/services/cluster/internal/kubestore/janitor.go`
- **Records:** [judge the cache size limit on the pages in use](../../../../local-server/docs/adr/2026-12-01-judge-the-cache-size-limit-on-the-pages-in-use.md)
- `TestSweepMarksAFileOverItsLimit`, `TestSweepPublishesOnlyWhenTheVerdictChanges`, `TestStatsReportsTheJanitorsVerdict` — the janitor judges each sweep and publishes the edge.
- `TestAReaderOnTheLogDoesNotHoldTheVerdict`, `TestTheSizeLimitCountsAPageInTheLogOnce`, `TestTheSizeLimitDoesNotCountFreePages` — the verdict is the pages in use, whatever the log and the freelist hold.
- `TestOpenWriterCutsTheLogBackAfterALargeTransaction` — after a large transaction whose checkpoint moved the whole log, one small write cuts the log to `sqlitepool.JournalSizeLimit`.
- `TestSweepCutsTheLogBackAfterALargeTransaction` — after a large transaction, with no reader open, a sweep with no write before it cuts the log to `sqlitepool.JournalSizeLimit` or less.

### DATA-10

- **Where:** `local-server/internal/services/cluster/caches.go`
- **Records:** [a stopped cache is held by its record](../../../../local-server/docs/adr/2026-09-03-a-stopped-cache-is-held-by-its-record.md)
- `TestCachePassStopsACacheOverItsSizeLimit`, `TestCachePassKeepsACacheStoppedOnceItsFileIsClosed`, `TestCachePassDoesNotStopACacheOnBytesAlone`, `TestCachesWatchHealthKeyedStateReportsACacheStoppedByItsCeiling`, `TestClearingACacheRequeuesItsRecord`, `TestCachePassRestartsACacheBackUnderItsLimit`, `TestStatsReportsTheSameLiveBytesOnceTheFileIsClosed` — the cache pass stops the sync and says why, and holds the stop on the measure the janitor judged.

### DATA-11

- **Where:** `local-server/internal/services/cluster/internal/kubestore/janitor.go`
- **Records:** [bound the cache by total size](../../../../local-server/docs/adr/2026-09-03-bound-the-cache-by-total-size.md)
- `TestTheAgeLimitTakesAnOldDeletedEvent`, `TestEachCapKeepsItsNewestDeletedEvents`, `TestAFullOtherCapTakesNoWarningEvent`, `TestACapTrimsOnePruneToItsHighestUIDs`, `TestTrimHistoryBoundsTheDeletedEvents` — the janitor bounds the deleted events by age and two caps.

### DATA-12

- **Records:** [TODO](../TODO.md#security)
- Note: no spec yet.

### DATA-13

- **Records:** [TODO](../TODO.md#security)
- Note: no spec yet.

### DATA-14

- **Records:** [TODO](../TODO.md#security)
- Note: no spec yet.

### DATA-15

- **Where:** `local-server/internal/services/cluster/fingerprintkey.go`, `local-server/internal/services/cluster/internal/kubestore/fingerprint.go`
- `TestTheFingerprintKeyNeverReachesTheCacheFile` — neither the key nor its base64 is in the cache file, its WAL or any column.
- `TestTheFingerprintKeyNeverReachesALog` — a log line handed the key shows `[redacted]`.
- `TestAFingerprinterHoldsTheDerivedKeysNotTheKey` — the store holds only the derived keys.
- `TestEveryPathIsUnderItsKind` — the key file is under `<data>`, apart from the caches under `<cache>`.
- `TestAStartWithNoFingerprintKeyFileMakesAndSavesOne`, `TestTheNextStartReadsTheSameFingerprintKey`, `TestAFingerprintKeyFileThatDoesNotParseIsReplaced`, `TestAFingerprintKeyFileOfANewerVersionIsLeft`, `TestAFingerprintKeyThatCannotBeSavedIsNotUsed`, `TestAFingerprintKeyFileThatCannotBeReadLeavesNoKey` — the file's life.
- `TestAFingerprintKeyFileOthersCanReadIsMadeOwnerOnly` — on Unix an existing file is made owner-only before its key is used.
- `TestAFingerprintKeyFilePastTheLimitIsLeft`, `TestAFingerprintKeyPathThatIsNotARegularFileIsLeft` — a file past 4 KiB, a link or a FIFO is left in place, never read, followed or waited on.
- `TestAClosedFingerprintKeyIsForgotten` — the key's registrations with `safe` end with the service.
- **Records:** [security record](../security/2026-11-30-fingerprints-of-redacted-values.md)
