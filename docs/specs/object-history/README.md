# Object history

Branch: `wip/object-history`.

The desktop's cluster cache records how each object's status changed. These steps make that record answer one question: **which change caused the problem?**

Two things stand in the way today. The history of an object is deleted with it, and the objects worth asking about are often gone. And the cache does not record what changed in an object's spec.

| Step | Spec | Answers |
| --- | --- | --- |
| 1 | [Keep deleted objects and their history](1-deleted-objects.md) | [#1722](https://github.com/kubetail-org/kubetail/issues/1722) |
| 2 | [Record each spec change as a diff](2-spec-changes.md) | [#1723](https://github.com/kubetail-org/kubetail/issues/1723) |

Step 2 is built after step 1 has landed on the branch. It records a deleted object as step 1's row, and its rows are kept and trimmed by step 1's rules.

Both steps hold to the following.

- **Where the code is.** Paths are under `apps/desktop/sidecar/internal/services/cluster/internal/kubestore/` unless stated.
- **No migration.** The app has not shipped, so `migrations/0001_init.sql` is edited directly. A task that edits it also updates the file's SHA-256 in `shippedMigrations` (`schema_test.go`).
- **A cache file an earlier build made is recreated, not migrated.** It lacks the new tables and columns. With the app stopped, a developer deletes the dev build's `<cache>/kube/` folder, and the next sync fills a new file. `make clean-desktop-data` does it too, and also deletes the dev build's chats, settings and logs. No step handles a row an earlier build wrote.
- **No new read contract.** KubeQuery's views change, but they are still read through `Store.Query`. The webview reads none of this.
- **A task that changes a view also changes, in the same task**: the prompt (`internal/tools/kubequery/prompts/kubequery.md`), its copies (`make generate-desktop-prompts`), and the tests that list views and columns (`query_test.go`, `kubequery_test.go`).
- **"The histories"** are `phase_history`, `condition_history` and `container_status_history`, and from step 2 `spec_changes`.
