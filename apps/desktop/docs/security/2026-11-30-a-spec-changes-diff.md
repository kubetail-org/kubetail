# Security record — A spec change's diff, 30 November 2026

**Subject:** the cluster cache records each change to an object's spec, labels or annotations as
a diff, a row of `spec_changes` (`kubestore/spec.go`, `kubestore/specdiff.go`), and KubeQuery
reads the rows through the `spec_changes` view. The living model is
[security-model.md](../security-model.md); KubeQuery's own record is
[KubeQuery reads the mirror](2026-09-27-kubequery-reads-the-mirror.md).

## What widens

**A value can leave its body.** A diff entry holds a field's path and its old and new values, so a
query can select one scalar out of an entry, `changes ->> '$[0].new'`, without the key that named
it. KubeQuery's renderer masks a cell by its structure and its text
([MODEL-15](../security-model/model-providers.md#model-15)): it masks a value under a credential's
key, and a scalar picked out alone has no key left to find.

**Old values stay.** A body holds a field's current value. A diff holds the values a field had
before, for 30 days and about 100 rows per object.

## What holds it

- **The writer masks every value before it stores it.** Each value an entry keeps goes through
  `safe.MaskCredentials`, as the renderer would mask it in the body it sat in, and a member that
  holds a credential is compared whole and stored as `[redacted]`, never walked into
  (`TestADiffMasksCredentials`). No query reaches a credential's value, whole or picked out of an
  entry: an env var's, a ConfigMap's `password`, a named setting outside a list, an item of a list
  compared by index, a list under a credential's key, a value long only before it is masked
  (`TestADiffsCredentialsReachNoQuery`).
- **A path is redacted segment by segment.** A key or a list item's name is redacted as text
  before it joins a path, where a rule that reads a credential at the start of a line would no
  longer find it (`TestAPathRedactsAKeyAndAnItemsName`).
- **A Secret's values are never stored.** The cache keeps none, so a change to one is an entry
  that says the values may have changed, with none of them (`TestASecretChangeIsRecordedWithoutItsValues`).
- **The renderer still runs over every cell.** Rows of a Deployment, a ConfigMap and a Secret,
  read through the tool, hold no value, whole, picked out or in a path
  (`TestASpecChangesCredentialsReachNoAnswer`).

## Residuals

- A credential under an ordinary name (`DB_URL` with a password in it) is stored as it is, unless a
  rule's shape catches it, as in a body.
- A reader of the table other than KubeQuery gets the writer's masking and not the renderer's
  patterns. There is none.
- A Secret whose values change in the same write as a label or an annotation shows only that
  change, so a Secret change without the values entry does not mean its values stayed the same.
