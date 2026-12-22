---
title: Store a keyed fingerprint of each redacted value, under one key per install
date: 2026-11-30
scope: local-server
status: Accepted
---

# Store a keyed fingerprint of each redacted value, under one key per install

## Context

The cache redacts every credential the `redactions` table names at write time
([secret redaction](2026-08-30-secret-redaction-at-write-time.md)): a Secret's values, a cert-manager
keystore password, a Grafana datasource's `secureJsonData`. Each was stored as `[redacted]`, so two
things could not be seen: a value that changed (the stored body was the same before and after), and a
value two objects share (every value read the same). The chat model reads the cache through
KubeQuery, and "does this Deployment's Secret hold the same password as the one that works" is a
question it could not answer.

That ADR rejected storing any function of a secret, because an unkeyed hash of a low-entropy value is
a credential oracle for whoever holds the file. A keyed hash narrows that to whoever holds the file
and the key.

## Decision

**A redacted value is stored as a fingerprint**, `[redacted-<12 hex digits>]`: the first 6 bytes of
HMAC-SHA-256 of the value, under a key derived once from the install's key.
`kubestore/fingerprint.go` builds the fingerprint and is the only writer of its format; only the
cache's `sanitize` writes one. `lib/safe` keeps the bare mark.

**What is hashed is the value alone.** Text is hashed under the key derived with the label
`kubetail-redaction-fingerprint/v1`: a core Secret's value as the bytes its base64 decodes to (its
whole text when it is not valid base64), and any other string as its UTF-8 bytes. Anything else is
hashed as its JSON, with an object's keys sorted, under the key derived with
`kubetail-redaction-fingerprint-json/v1`, so `true` and `"true"` differ and a change of type alone
is a change. No uid, path, kind or cluster goes in, so equal values get equal fingerprints wherever
they are. An empty value (`""`, `null`, `{}`, `[]`) is stored as it is.

**One key fingerprints every cluster of an install, and it is a file in the data folder**:
`<data>/fingerprint-key.json`, `{"schemaVersion":1,"key":…}`, the key 32 random bytes, mode 0600, written
atomically. `cluster.New` reads it, or makes and saves it, before any cache is written; it is
registered with `safe.AddSecret` and never written to a cache file or a log. A newer build's file, or
one that cannot be read or saved, leaves the caches storing `[redacted]`. A file that does not parse
is replaced. The caches are in `<cache>`, so a cache file copied elsewhere never carries the key.

**`body_hash` is the hash of the stored body, fingerprints included.** An unchanged relist under the key that
fingerprinted a row takes the touch, as for any kind. A new key is a change to every redacted value: the
next relist writes the new fingerprints and moves `write_seq` and `changed_at`.

**KubeQuery's renderer makes no exception for a fingerprint.** It masks every string under a key named like a
credential; the model reads a fingerprint by selecting the value as a cell of its own, from a core Secret's
`data`. The sandbox's write guard refuses a whole
fingerprint as it refuses `[redacted]`, in a Secret's data once decoded, so a fingerprint the model
read is never written back in place of a value.

## Alternatives considered

**Keep the bare mark** and answer "did it change" from `resourceVersion`. It cannot say which key
changed, and it cannot say that two objects hold the same value at all.

**Keep the key in the OS keyring.** A keyring read can wait on an unlock prompt, and some machines
have none, such as a headless Linux session without a Secret Service. Writes could not wait for it,
so a cache was written with the bare mark until the key arrived, and the fingerprints then had to arrive without
reading as a change: `body_hash` had to be blind to fingerprints, and every body of a redacted kind was
written whole on every relist, about 8 times the cost of an unchanged Secret page. What the keyring
adds is protection from a reader who holds the disk but cannot run as the user, which the cache's own
contents already lack ([the cache is ordinary application data](2026-09-02-the-cache-is-ordinary-application-data.md)).

**Put the key beside the caches in `<cache>`.** A cache folder copied for a bug report, or a backup of
it, would carry the key with the fingerprints.

**A key per cluster.** It would end at a cluster's edge what a reader who knows one cluster's value
learns about another's, and it would also end the reason for the feature: a credential that
production shares with development has two fingerprints.

**Mix the uid or the path into the hash.** Fingerprints would no longer compare across objects, which is the
question the feature answers.

**A longer fingerprint.** Six bytes keep a body small and a collision rare: about one chance in 6 million in
an install of 10,000 redacted values. A reader treats equal fingerprints as "very likely equal".

**Make the renderer show a string that looks like a fingerprint.** A cell is the result of any SQL, so a
string's spelling cannot show that `sanitize` wrote it; a Pod's `DB_PASSWORD` whose value is text in a
fingerprint's shape would be shown in the clear.

## Consequences

A changed credential changes the stored body at its own path, in every redacted kind, and KubeQuery
can find reuse within and across clusters. Every cache is fingerprinted from its first write, on every OS.

The cache now holds a function of each credential. Who holds a cache file learns which redacted
values are equal. Who also holds the key file, a reader of the whole disk or of a backup that has
both, or code that runs as the user, can test guesses, and a dictionary password falls. A reader
without the key who knows one value, or can write a Secret into a mirrored cluster, learns where else
it is used. Fingerprints reach the model provider. The security model's `DATA-1` and `DATA-15` state what is
protected.

Every redacted value is hashed on every relist: an unchanged page of 500 small Secrets costs about a
third more with a key than without one (`notes/kubequery.md`). A Pod's relist does not move.

Losing the key file makes a new key at the next start, and each relist then rewrites its redacted
rows as changed. Until a row is relisted, the same value has two fingerprints, and nothing tells them apart:
a reader is led to think two equal values differ, never that two different values are equal.

`redactionsFor` still reads the body's own identity: routing it through the worker's configured kind
reintroduces the bypass.

## Revisit when

The cache gains encryption at rest, which would put the key and the caches behind one protection, or
a platform gives Local-Server a key store that answers at once on every OS.
