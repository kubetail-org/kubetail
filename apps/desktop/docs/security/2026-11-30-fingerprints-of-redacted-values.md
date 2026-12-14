# Security record — a keyed fingerprint of each redacted value, 30 November 2026

**Subject:** the cache stores each redacted value as a fingerprint, `[redacted-<12 hex digits>]`, a keyed
hash of the value under one key per install, kept in a file in the data folder. The living model is
[security-model.md](../security-model.md); the decision is the
[ADR](../../../../local-server/docs/adr/2026-11-30-store-a-keyed-fingerprint-of-each-redacted-value.md).

## What it changes

The cache held nothing derived from a credential. It now holds a keyed hash of each value the
`redactions` table names: a core Secret's values, a cert-manager keystore password, a Grafana
datasource's `secureJsonData`, a dashboard's public access token. Equal values get equal fingerprints in
every cluster's cache, so a reader can see that two objects hold the same value, and a changed
value changes the stored body. The key is 32 random bytes in `<data>/server/fingerprint-key.json`, owner-only,
which `cluster.New` reads or makes before any cache is written; the caches are in `<cache>`. With no
key, the cache stores `[redacted]`.

## What holds

- **No value reaches the cache file.** Every column of every table, with every body inflated,
  holds none of the values written, changed or deleted (`TestNoRedactedValueReachesTheCacheFile`).
- **The key is in one file, `<data>/server/fingerprint-key.json`, and in memory.** Neither it nor its base64
  is in the cache file, its WAL or any column (`TestTheFingerprintKeyNeverReachesTheCacheFile`). No
  log line holds it: it is registered with `safe.AddSecret` when it is loaded
  (`TestTheFingerprintKeyNeverReachesALog`). The store holds only the derived keys
  (`TestAFingerprinterHoldsTheDerivedKeysNotTheKey`).
- **The key is kept apart from the caches.** It is under `<data>`, the caches under `<cache>`
  (`TestEveryPathIsUnderItsKind`), so a cache file copied elsewhere never carries it. A file that
  cannot be read or saved leaves the caches storing `[redacted]`
  (`TestAFingerprintKeyFileThatCannotBeReadLeavesNoKey`, `TestAFingerprintKeyThatCannotBeSavedIsNotUsed`).
- **The key file is owner-only on Unix.** A new file is written 0600. An existing file is made 0600
  before its key is used, so a key restored from a backup in a folder others can open is not left
  readable (`TestAFingerprintKeyFileOthersCanReadIsMadeOwnerOnly`). On Windows `Chmod` sets only the
  read-only bit, so the file relies on the profile folder's ACL, as the cache files do
  ([ADR](../adr/2026-09-02-windows-cache-files-rely-on-the-profile-acl.md)).
- **The path is checked before it is opened.** A link, a FIFO or a file past 4 KiB is left in place
  and the caches store `[redacted]`: nothing is followed, waited on, read whole or replaced
  (`TestAFingerprintKeyPathThatIsNotARegularFileIsLeft`, `TestAFingerprintKeyFilePastTheLimitIsLeft`).
- **The key is blanked in logs while the service holds it.** Its registrations with `safe` are
  forgotten when the service closes (`TestAClosedFingerprintKeyIsForgotten`).
- **Every fingerprint can reach the model.** KubeQuery runs any read-only SQL, and a whole body shows a
  fingerprint under a key not named like a credential (`TestAWholeSecretBodyShowsAFingerprintUnderAPlainKeyAndMasksItUnderAPassword`).
  The renderer masks every string under a key named like a credential, so a string a cluster wrote in
  a fingerprint's shape stays masked there (`TestAFingerprintShapedValueThatAPodHoldsIsMasked`).
- **A fingerprint cannot be written back in place of a value.** The sandbox's write guard refuses a body
  carrying a whole fingerprint, as text, in a decoded base64 value or in a helm release's manifests,
  as it refuses `[redacted]`
  (`TestAWriteCarryingACacheFingerprintIsRefused`).

## Residual risk

| Who | Holds | Learns |
| --- | --- | --- |
| A thief of the disk or a backup; another tool that reads the cache | the cache file | Which redacted values are equal, across every object and cluster of the install |
| The model provider; a reader of a chat in `app.db` | the fingerprints a query returned | The same, for those fingerprints |
| A thief of an unencrypted disk; a backup that holds both `<data>` and `<cache>` | a cache file and the key file | It can test guesses. A dictionary password falls; a random token does not |
| Code that runs as the user | the same | The same. It can also read the kubeconfig and ask the cluster while the credentials work |

A reader without the key can still learn where a value is used if it already knows the value and
sees its fingerprint, or if it can write a Secret into a cluster the app mirrors and read the fingerprint back.
One key fingerprints every cluster, by decision: that is what shows a credential reused across clusters,
and also what carries a known development credential's fingerprint to production. Text in a cluster can
ask the model to compare fingerprints; the model has no key, so it learns no more than such a reader.
A fingerprint's spelling does not show that the cache wrote it: text in a cluster shaped like one
reads to the model as one, so at worst the model reports a likely reused credential that is not.
A fingerprint is 48 bits: an install of 10,000 redacted values has about one chance in 6 million that two
different values share one. The cache outlives the credentials and has no retention policy
(`DATA-12`), so the file and the key confirm a guess at a value as it was.
