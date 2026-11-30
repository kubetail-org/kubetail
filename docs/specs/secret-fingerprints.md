# Fingerprint redacted values in the cache with a keyed hash

Answers [#1739](https://github.com/kubetail-org/kubetail/issues/1739). Branch: `wip/secret-fingerprints`.

## Summary

The desktop app keeps a local copy of each cluster's objects in a SQLite file, the cache. It stores every credential it knows of as `[redacted]`: a Secret's values, a cert-manager keystore password, a Grafana datasource's `secureJsonData`.

So two things cannot be seen:

- **A value that changed.** The stored body is the same before and after.
- **A value that two objects share.** Every value reads the same.

This spec stores a **fingerprint** in place of the bare mark: `[redacted-9c41d2aa0b7e]`. The fingerprint is a keyed hash of the value. Equal values get equal fingerprints, and a fingerprint cannot be turned back into its value without the key.

A changed value then changes the stored body, at its own path, in every kind. The chat model's SQL tool, KubeQuery, can tell that two Secrets hold the same password, or that a Deployment's Secret differs from the one that works.

The key is one per install, so a value has the same fingerprint in every cluster's cache: a user can see a password that production shares with development. It lives in the OS keyring and never in the cache file. With no keyring, the cache stores `[redacted]` as it does today.

**Where the code is.** Paths are under `apps/desktop/sidecar/internal/` unless stated, and `kubestore` is `services/cluster/internal/kubestore/`.

**No schema change.** No table or column is added. One comment in `kubestore/migrations/0001_init.sql` changes, so its SHA-256 in `shippedMigrations` (`schema_test.go`) changes with it.

**No new read contract.** KubeQuery reads the same views through `Store.Query`. The webview shows a fingerprint wherever it showed `[redacted]`.

## The fingerprint

```
[redacted-9c41d2aa0b7e]
```

A fingerprint is 12 hex digits: the hash of the value, and nothing else.

- **The key** is 32 random bytes from `crypto/rand`.
- **The fingerprint key** is derived from it once, when it is loaded: the HMAC-SHA-256 of the label `kubetail-redaction-fingerprint/v1` under the key.
- **A fingerprint** is the first 6 bytes of HMAC-SHA-256 of the value under the fingerprint key, as 12 hex digits.

The label names the scheme. A build that changes what goes into the hash changes `v1`, so its fingerprints differ from these.

**The input is the value alone, and one key fingerprints every cluster.** No uid, path, kind or cluster goes in. Equal values get equal fingerprints wherever they are. A user should be able to see a credential reused across clusters, and a later audit feature finds reuse the same way.

### What is hashed

The input is fixed for every kind now, so a fingerprint stored today stays comparable with one written later.

| Value | Input |
| --- | --- |
| A value of a core Secret's `data` | the bytes its base64 decodes to |
| Any other string | its UTF-8 bytes |
| Anything else: a number, a boolean, an object, a list | its JSON as `json.Marshal` writes it, with an object's keys sorted |
| A masked span of a string, when a mode masks one | the span's UTF-8 bytes |

So a Secret's `password` and a keystore's `password` that hold the same text get the same fingerprint.

- **A Secret value that is not valid base64** is hashed as its UTF-8 bytes, whole. The stream decoder hands over the bytes before the bad part first, so the HMAC is `Reset` before the string goes in. The server never sends such a value.
- **A number and a string with the same digits get the same fingerprint**: `5` and `"5"`. That is accepted.
- **An empty value is stored as it is**: an empty string, `null`, `{}` and `[]`. A fingerprint of nothing would say the same thing in more bytes.
- **A field the redactor cannot read is dropped**, as today.

`redactValue` and `redactMapValues` keep their shapes: a scalar becomes one fingerprint, and each value of a map becomes its own fingerprint, keys kept. `dropField` is unchanged.

### One format, in `kubestore`

`kubestore/fingerprint.go` builds a fingerprint: `[redacted-`, 12 lowercase hex digits, `]`. Nothing else writes the format, and nothing reads a string's spelling to decide that it is a fingerprint.

**Only the cache's `sanitize` writes fingerprints.** `lib/safe` does not change: `safe.Redacted`, `safe.Redact` and `safe.RedactJSON` keep the bare mark and their rules.

## The key

### Where it lives

One keyring entry, under the app's keyring service (`Kubetail`, or `Kubetail-dev`), read through the keyring the sidecar's services share:

| Account | Value |
| --- | --- |
| `cache-fingerprint-key` | `{"v":1,"key":"<the 32 bytes, base64>"}` |

A dev build and a release use different services, so they have different keys, as they have different cache folders.

The key is never written to the cache file, a log, a flag, an environment variable or any other file. It is registered with `safe.AddSecret` when it is loaded.

### Loading it

`services/cluster` loads the key on a goroutine of its own when the service starts, with `oskeyring.Read`. No constructor calls the keyring, which is the rule for every keyring read.

| The read answers | Then |
| --- | --- |
| an entry this build can parse | use its key |
| no entry | make a key, save it, use it. If the save fails, there is no key |
| an entry that does not parse | delete it, then as for no entry |
| an entry with a newer `v` | leave it. There is no key |
| an error: no keyring, a dismissed unlock prompt | there is no key |

**The sync never waits for the key.** Until the read answers, and for good when there is no key, a write has no fingerprinter. On Linux with a locked keyring the read answers when the user unlocks it.

### Handing it to the store

`kubestore.NewManager` takes the source of the key as an option. The source answers the current fingerprinter, or nil when there is none. `projectObject` asks once per body, so one body is fingerprinted under one key. `sanitize` takes the fingerprinter as a parameter, and a nil fingerprinter is today's behaviour, byte for byte.

The fingerprinter builds one HMAC for a body, the first time a redaction finds a value, and calls `Reset` between values. A body with nothing to redact builds none. Workers project in parallel, so an HMAC is never shared between bodies.

A Secret value is decoded as a stream into the HMAC (`base64.NewDecoder`), so a 1 MiB Helm release is not copied.

### A new key

There is no gesture that resets the key. It changes when its entry is gone: the user deleted it, `make uninstall-desktop` removed it, or the cache folder was copied to another machine. The next launch makes a new one.

A row is rewritten under the new key at its next relist with it. Until then the cache holds fingerprints of both keys, and nothing tells them apart: the same value has two fingerprints. A reader takes them for different values. It is never led to take two values for equal.

## Writing a fingerprinted body

**`body_hash` is the hash of the keyless body.** The keyless body is what `sanitize` returns with no fingerprinter: the body with every redacted value as `[redacted]`, which is what the cache stores today. So `body_hash` has today's value for every object, whatever key fingerprinted the stored body, or none. The stored body, `raw_json`, is the fingerprinted one.

The hash says whether the object changed. It does not say which fingerprints the stored body holds, and that is the point: three writes change the fingerprints though the object did not change.

- A row stored with `[redacted]` is written with a key.
- A row stored with fingerprints is written with no key, at a launch whose keyring is slow or locked.
- A row stored under one key is written under another.

None of them moves `body_hash`, so none moves `changed_at` or `write_seq`: `stmtUpsertObject` keeps both when the hash and the identity match, as it does today. A query for recent changes does not return every Secret after a launch.

### When a body is rewritten

A relist of an unchanged object takes `stmtTouchUnchangedObject` and writes `updated_at` alone. With the hash blind to fingerprints, that shortcut would leave a row's fingerprints as they were for good. So:

**A body of a redacted kind skips the shortcut and is written whole, unless it is a core `v1` Secret written with no key.** A redacted kind is one the `redactions` table names, by the body's own `apiVersion` and `kind`.

| Kind | Key | An unchanged relist |
| --- | --- | --- |
| not redacted: a Pod, a ConfigMap | either | `updated_at` alone, as today |
| a core Secret | a key | writes the row, with this key's fingerprints |
| a core Secret | none | `updated_at` alone. Stored fingerprints stay |
| any other redacted kind | a key | writes the row, with this key's fingerprints |
| any other redacted kind | none | writes the row, with `[redacted]` |

In every row the stamps stay.

- **A row written before the key was ready is fingerprinted at the next relist with a key.** So is a row fingerprinted under a key that was lost.
- **A launch with no key does not strip a Secret's fingerprints.** They are still right: the server moves `metadata.resourceVersion` on every write to a Secret, the keyless body holds it, and so an equal hash means the values are the ones the fingerprints were taken from.
- **A custom resource gets no such promise, so its fingerprints are not kept.** A CRD's conversion or defaults can change what the server returns under one `resourceVersion`. If that changes only a redacted field, the hash is the same and a kept fingerprint would be stale. A keyless write stores `[redacted]`, and the next write with a key fingerprints it again.
- **A fingerprint rewritten alone moves no stamp**, so a reader that follows a cursor does not read the row again. An open view of a Secret shows the old mark until it next reads the object.

`projectObject` runs `sanitize` once for a kind that is not redacted, and once with no fingerprinter: one marshal and one hash, as today. A body of a redacted kind written with a key takes two runs, one for the hash and one for `raw_json`.

## Comparing two marks

A fingerprint is evidence, not proof. The prompt gives the model this table.

| One | The other | Says |
| --- | --- | --- |
| a fingerprint | an equal fingerprint | the values are very likely equal. Two different values share a fingerprint once in 2⁴⁸ pairs, and a number and a string with the same digits share one |
| a fingerprint | a different fingerprint | the values differ, if one key fingerprinted both. Nothing in the cache says which key fingerprinted a row, so after a key was lost the same value can have two fingerprints |
| a fingerprint | `[redacted]` | nothing |
| `[redacted]` | `[redacted]` | nothing |

## KubeQuery

### The render

**The render does not change.** KubeQuery masks every string under a key named like a credential (`safe.RedactJSON`), and a fingerprint is no exception. A cell is the result of any SQL, so a string's spelling cannot show that `sanitize` wrote it: a Pod's `DB_PASSWORD` whose real value is the text `[redacted-9c41d2aa0b7e]` must stay masked.

So in a whole body, a fingerprint shows under a plain key (`tls.crt`, `username`) and reads `[redacted]` under `password`. The model reads a fingerprint by selecting the value as a cell of its own, which is text and goes through `safe.Redact`, whose patterns match no fingerprint:

```sql
SELECT o.namespace, o.name, d.key, d.value AS fingerprint
FROM objects o, json_each(o.body, '$.data') d
WHERE o.kind = 'Secret' AND o.api_group = '' AND o.namespace = 'shop'
  AND o.body ->> '$.apiVersion' = 'v1' AND o.body ->> '$.kind' = 'Secret'
```

**The query reads the body's own `apiVersion` and `kind`**, as `sanitize` does when it chooses what to redact. A custom resource whose kind is also `Secret` is not redacted, and its `data.password` selected alone would be shown in the clear. The row's `kind` and `api_group` come from the worker and only narrow the search.

A value selected alone is rendered the same way before and after this spec. A credential stored in the clear under a plain path could already be read so (`MODEL-15`'s residual), and this spec adds no other way.

### Prompt (`tools/kubequery/prompts/kubequery.md`)

Replace "A Secret's values in `body` are `[redacted]`" with text that tells the model the following, and give it the query above.

- `[redacted-<12 hex digits>]` stands for a credential's value. The value is never shown. Never guess a value from a fingerprint.
- A whole `body` shows `[redacted]` under a key named like a credential. To read the fingerprints, select the values as cells, with the query above.
- Select a value alone only from a field the cache redacts: a core `v1` Secret's `data`, checked by the body's own `apiVersion` and `kind`. Any other field can hold a credential in the clear.
- Equal fingerprints, both read from fields the cache redacts, mean the values are very likely the same. This holds across clusters: a fingerprint read from one cluster compares with a fingerprint read from another. Report it as a likely reused credential, when it matters to the question, and not as a fact.
- A string of a fingerprint's shape from any other field is ordinary text that someone wrote. It says nothing.
- Different fingerprints usually mean different values. They do not prove it: the same value can have two fingerprints for a while after the app's key was replaced. Say the fingerprints differ.
- A bare `[redacted]` says nothing. It is what the cache stores when it has no key.

Then regenerate the prompt's copies (`make generate-desktop-prompts`).

## The threat model

The cache held nothing derived from a credential. Now it holds a keyed hash of each one. This is what each reader learns.

| Who | Holds | Learns |
| --- | --- | --- |
| A thief of the disk or a backup; another tool that reads the cache | the cache file | Which redacted values are equal, across every object and cluster of the install. Not a value, unless a case below holds |
| The model provider; a reader of a chat in `app.db` | the fingerprints a query returned | The same, for those fingerprints |
| Code that runs as the user | the file and the key | It can test guesses: hash a candidate and compare. A password from a dictionary falls. A random token does not |

**A reader without the key can still learn a value in two cases.** Both need fingerprints it can see: the file, a chat, or what a provider was sent.

- **It knows a value already.** Someone who knows a credential of the development cluster, and sees its fingerprint, recognizes the same credential in production. One key fingerprints every cluster of the install, so the fingerprint is the same. They then hold a working production credential.
- **It can choose a value.** Someone who can write a Secret into any cluster the app mirrors can write a guess and look at its fingerprint. Each write tests one guess against every redacted value of the install.

Text in a cluster can also ask the model to compare fingerprints and report the answer. The model has no key, so it can do no more than a reader of the two cases above.

**The key is install-wide by decision.** It is what makes the first case cross clusters, and it is also what shows the user a credential reused across clusters, which is the reason for it. A key per cluster would end both at the cluster's edge.

Three things bound the last row of the table.

- **Code that runs as the user can already read the kubeconfig and ask the cluster**, while the credentials work. What is new is after they stop working: the file and the key still confirm a guess at a value as it was. The cache outlives the credentials, and its retention is not built (`DATA-12`).
- **The key is not in a backup of the cache folder.** A keyring is stored apart and locked by the user's login.
- **Each install has its own key.** Fingerprints from two machines never compare, so a shared transcript links nothing to another user's cache.

A fingerprint's hash is 48 bits. An install with 10,000 redacted values has about one chance in 6 million that two different values share a fingerprint, and one with 100,000 about one in 60,000.

## Tasks

Build these in order. After each one, the checks must pass.

1. **The fingerprinter.** Add `kubestore/fingerprint.go`: the fingerprint's format, the fingerprint key, the inputs of *What is hashed*, the streamed Secret value, and a test of fixed vectors. `sanitize` takes a fingerprinter. Nothing passes one yet, so every existing test passes unchanged.
2. **The write rules.** `projectObject` hashes the keyless body, and `insertObjectRow` skips the touch as *When a body is rewritten* says. Update the comment on `body_hash` in `0001_init.sql`.
3. **The key.** The keyring entry and its load in `services/cluster`, the option on `kubestore.NewManager`, and the keyring passed to `cluster.New` from `app/runtime.go`. Add the tests that pin the boundary.
4. **The prompt**, its example query, its copies and the notes.
5. **Measure and document.**
   - Run `BenchmarkWriteAPodPage` before and after. A Pod has nothing to redact: if the page moves, stop and raise it on the `wip/secret-fingerprints` PR.
   - Add a benchmark of a relist page of 500 Secrets of a few short values each, with and without a key. If the fingerprinted page takes more than 10% longer, stop and raise it.
   - Add a benchmark of a page of Helm release Secrets of 1 MiB each. Record the cost of a fingerprint per MiB. If it is over 5 ms, stop and raise it.
   - Write the numbers and an example query in `apps/desktop/docs/notes/kubequery.md`: which core Secrets hold the same value as a given Secret key.

## Done when

**The fingerprint**

- A fixed key and a list of fixed values give the fingerprints the test holds: a Secret value, a string, a number, an object whose keys were built in two orders, and a list. A change to the scheme fails this test.
- The same text in a Secret's `data` and in a Certificate's keystore password gets the same fingerprint.
- Two different values get different fingerprints. The same value in two clusters' caches gets the same fingerprint.
- An empty Secret value is stored as `""`. An empty `secureJsonData` is stored as `{}`.
- A Secret whose `data` is not a map, and a password that is not a string, are dropped as today.
- A Secret value whose base64 is valid at the start and invalid at the end gets the fingerprint the test holds: the fingerprint of its whole text, with nothing of the decoded start in it. The write does not fail.
- The same value under two keys gets two different fingerprints.

**A change**

- A Secret whose value alone changed is stored with a new fingerprint at that key, and the other keys' fingerprints are the same.
- A changed keystore password in a Certificate, and a changed value in a GrafanaDatasource's `secureJsonData`, each change the stored fingerprint.
- A Secret relisted unchanged under the same key holds the same body, and neither stamp moves.

**A refingerprint**, each with the object's `resourceVersion` fixed

- A Secret has the same `body_hash` stored with no key, with a key and under another key, and it is the hash today's build stores.
- A Secret stored with `[redacted]` is relisted with a key. Its body holds fingerprints. `write_seq` and `changed_at` did not move.
- A Secret stored with fingerprints is relisted with no key. Its fingerprints and both stamps are as they were.
- A Secret stored under one key is relisted under another. Its body holds the new key's fingerprints, and neither stamp moved.
- A Secret whose one value is `""`, stored with no key, is relisted with a key. Its body holds `""`, and neither stamp moved.
- A Certificate stored with a fingerprinted keystore password is relisted with no key, with a different password. Its body holds `[redacted]`, and neither stamp moved. Relisted again with a key, it holds the new password's fingerprint.
- A Secret whose value changed, with a new `resourceVersion`, moves both stamps.
- A Pod relisted unchanged, with a key, takes the touch: one statement runs.
- After a relist of a whole cache under a new key, a query for the objects changed in the last minute returns none of them.

**No key**

- With a keyring that fails, and before the key's read answers, a Secret's values are stored as `[redacted]`.
- With no key, every test of `sanitize` passes unchanged.
- A sync started while the keyring's read is held writes its first page before the read answers.

**The key**

- A launch with no entry saves one. The next launch reads the same key and writes the same fingerprints.
- An entry that does not parse is replaced. An entry with a newer `v` is left, and the cache stores `[redacted]`.
- A save that fails leaves no key in use.

**The boundary**, each test named for its property

- `TestNoRedactedValueReachesTheCacheFile`: Secrets, a Certificate and a GrafanaDatasource are written, then changed, then deleted. After each of the three, no column of any table holds a value, with every body inflated.
- `TestTheFingerprintKeyNeverReachesTheCacheFile`: the bytes of the cache file and its `-wal` hold neither the key nor its base64, and no column holds either.
- `TestTheFingerprintKeyNeverReachesALog`: a log line that is handed the key shows `[redacted]`.
- `TestProjectRedactsSecretValues` and the other tests behind `DATA-1`, `DATA-3` and `DATA-4` pass, with fingerprints where they expected marks.

**KubeQuery**

- A query that selects a Secret's whole body returns a fingerprint under a plain key and `[redacted]` under `password`.
- The prompt's query returns the fingerprint of every key of a core Secret, `password` among them.
- A custom resource of kind `Secret` in another API group holds a plain `data.password`. The prompt's query returns no row for it.
- A Pod has an env var named `DB_PASSWORD` whose value is the text `[redacted-9c41d2aa0b7e]`. A query that selects the Pod's whole body returns `[redacted]` in its place.
- A query finds, by its fingerprint, the other core Secrets that hold a Secret key's value.
- `safe`'s tests pass unchanged.
- The prompt, its copies and the notes describe fingerprints.

**Checks**

- `make lint-desktop vet-desktop test-desktop` passes.
- `make cover-desktop` reports no uncovered changed line.

## Risks

- **A fingerprint is a function of a credential.** Whoever holds the file and the key can test guesses. See *The threat model*.
- **Fingerprints reach the model provider.** A provider that sees two chats can tell that two clusters share a credential. It cannot tell what the credential is.
- **Equal fingerprints can reveal a weak setup to anyone who reads the file**: one password used in forty Secrets.
- **On Linux with a locked keyring, rows store the bare mark until the user unlocks it**, and each stays so until its next write. A kind whose watch resumes from its saved position may not relist for a long time.
- **A machine with no keyring never fingerprints.** A headless Linux session without a Secret Service stores `[redacted]`.
- **A relist hashes every redacted value**, changed or not, and with a key a body of a redacted kind is sanitized and marshalled twice and written whole, changed or not. A Pod is not. Task 5 measures it.
- **A reader who knows or can choose a value learns where else it is used**, with no key. See *The threat model*.
- **A string shaped like a fingerprint, in a field `sanitize` does not redact, reads as a fingerprint** when it is selected as a cell. Its author chose that text. A model could be led to think it equals a real fingerprint.
- **A fingerprint under a key named like a credential takes a second query to read.**
- **A rewritten fingerprint reaches an open view late.** No stamp moves, so nothing tells a reader to read the row again.
- **The redaction table is still incomplete.** A credential in a field no entry names is stored in the clear, as before, and gets no fingerprint.
- **After a key is lost, one value has two fingerprints** until every row is rewritten. See *A new key*.
- **Two different values can share a fingerprint**, rarely. A feature that alerts on a reused value must say "may be".

## Related work

- [#1723](https://github.com/kubetail-org/kubetail/issues/1723) records each spec change as a diff. With fingerprints, its diff finds a changed credential at its own path and needs no rule for Secrets. It needs a mark of its own for the key a row was fingerprinted under, or the first relist after a key is lost records a change to every redacted value.
- A security audit that alerts on a reused value or a well-known default, such as `changeme`, is built on these fingerprints. It gets a spec of its own.
- `DATA-12`, a retention policy for a cache, is not built. It bounds how long a file and a key can confirm a guess.

## Not in scope

- Recording when a value changed.
- Alerting on reused values or known defaults.
- A gesture that resets the key.
- Rewriting stored rows when the key arrives or changes.
- Fingerprinting in `safe.Redact` or `safe.RedactJSON`, which mask tool output.
- A mode of `sanitize` that masks part of a string.
- New entries in the `redactions` table.
- Encrypting the cache.

## When it lands

The PR that lands this work on `main` also does the following.

- **Writes a new ADR** in `apps/desktop/docs/adr/`. It records why the cache stores a keyed fingerprint of a redacted value, the threat model above, why the key is in the keyring and read by the sidecar, why one key fingerprints every cluster, why no stored value names its key, what goes into the hash and why it is the value alone, why a fingerprint's hash is 6 bytes, why an empty value is stored as it is, why the sync does not wait for the key, why `body_hash` is of the keyless body and a refingerprint moves no stamp, why a keyless write keeps a Secret's fingerprints and no other kind's, and why the renderer makes no exception for a fingerprint.
- **Flips [`2026-08-30-secret-redaction-at-write-time.md`](../../apps/desktop/docs/adr/2026-08-30-secret-redaction-at-write-time.md) to superseded** by the new ADR, which restates what still holds: redaction at write time, the table, and the lookup by the body's own identity. Repoints every link to it in the same commit.
- **Updates the security model** (`apps/desktop/docs/security-model/`). In `cluster-data.md`, `DATA-1` says a value is replaced by a keyed fingerprint, or by `[redacted]` with no key, and names the boundary tests. A new row says the fingerprint key stays in the keyring and memory. `credentials.md` gains the key. A review record goes in `apps/desktop/docs/security/`.
- **Updates `apps/desktop/docs/persisted-data.md`**: the OS keyring's row lists the fingerprint key, and the register gains a row for the `cache-fingerprint-key` entry, its `v`, and what a build does with a newer one. The cluster cache's row names the refingerprint tests. `make uninstall-desktop` deletes every entry under the service, so it needs no change.
- **Updates `services/cluster/CLAUDE.md`**, in *The store*: a redacted value is stored as a fingerprint, only `sanitize` writes one, `body_hash` is of the keyless body, and a body of a redacted kind skips the touch unless it is a keyless core Secret. If the guide goes over its byte budget, raise the budget and say why in the commit.
- **Updates `apps/desktop/docs/notes/kubequery.md`**: the example query and the measurements.
- **Updates the comment on `redactedValue`** in `kubestore/objects.go` and the comments in `0001_init.sql` that say what a stored body holds.
- **Deletes this spec** and closes #1739.
