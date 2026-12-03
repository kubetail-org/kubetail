# Show pod recovery progress across container retries

A brief retry should change what the pod row says while preserving the severity of an ongoing
failure. The Overview should count a pod from its third observed crash in one container’s
recovery episode until the pod clears that failure. [Issue #1855](https://github.com/kubetail-org/kubetail/issues/1855)

## What the user sees

Keep `status_reason` as the existing pod reader produces it. A query for
`status_reason = 'CrashLoopBackOff'` still finds the same waiting pods. Add nullable
`status_label` for the pill and `status_detail` for a short explanation available on hover
and keyboard focus. Use the verdict for tone, filters and counts. Both the Overview and the
object table render `label ?? reason`, including for rows written by an older writer.
An object with no status still has no pill.

| Label | When | Example detail |
| --- | --- | --- |
| Recovering · Waiting | A container that exited is waiting to restart. | api exited with code 1. Kubernetes will retry. |
| Recovering · Starting | The retry has a readiness probe and is unready. | api restarted and is waiting to become ready. |
| Recovering · Running | The retry is running through its stability window. | api is ready. Checking that this instance stays stable. |

## Episode rules

1. Key the episode by Pod UID and container name. Count a current termination when the effective
   restart policy calls for a retry. Under Always, exit zero counts from the first exit,
   including for restartable init sidecars. Under OnFailure, only a failed exit counts.
   Under Never, the ordinary status applies. An observed
   back-off opens an episode even if the cache missed the termination. Reading an old
   termination from an otherwise ordinary running pod cannot open one. Plain init containers
   follow the existing init status rules through successful completion. Terminal phases and
   deletion retain their existing precedence.
2. Count distinct qualifying exits. The first exit, its waiting state and the next run’s
   last termination describe one crash. Deduplicate by terminated container ID, then kubelet
   finish time. Without an identity, count the initial observation once and require evidence
   of another qualifying exit before advancing. Repeated relists and counter resets never
   increment by themselves. On first list in actual back-off, a restart count of at least
   three **and** a last run with a known duration under ten minutes seed the failing threshold.
   This is an inference about an established loop. Detail in that case says the container
   is repeatedly restarting and omits an exact episode count. Otherwise seed one known crash.
3. Keep the count until one instance runs continuously for ten minutes, the back-off reset
   interval used by the historical onset view. After crashes one and two, show a pending
   recovery label for 60 continuous seconds of readiness (running for an unprobed instance).
   Then resume ordinary display while retaining the count. A crash at 90 seconds reuses that
   count. From crash three, hold failing until one instance has run continuously for ten
   minutes. At ten minutes, clear the count and release the hold regardless of readiness.
   A still-unready pod returns to ordinary NotReady (pending) at that point. Its next
   qualifying exit opens a fresh pending episode at one. An instance change resets both
   windows. Losing readiness restarts only the readiness window.
4. Time live windows from the cache’s first observation of this running instance or its Ready
   transition, using the cache clock throughout. A completed run’s two kubelet timestamps
   can establish a ten-minute reset when processing a later crash. Compare the kubelet’s
   finish only with its own start. A relist after a gap can establish instance continuity
   from the same immutable container ID, but a Ready value either side cannot establish
   continuous readiness. Restart that window at the relist.
5. Derive one pod verdict per update. An independent failing condition such as a sibling’s
   image pull failure takes display priority even when a recovery episode is also failing.
   Detect it from the sibling states even when the pod reader selects another reason.
   Keep the ordinary pod reader’s reason in SQL. Use the winning sibling’s ordinary reason
   verbatim as the label (for example, `ImagePullBackOff`) and name that sibling in the detail. Otherwise choose the most severe visible episode, then Waiting,
   Starting, Running, then spec order. Preserve `status_first_seen_at` across changes of label
   or cause while the verdict holds. A recovery-derived verdict has no `status_cluster_at`.

## Cache and deadlines

Persist one current-state row per tracked container in `pod_recovery_episodes`, keyed by
`(pod_uid, name)`. Store its crash count, last counted failure identity, running instance,
and the cache-clock starts of its running and readiness windows. Retain the row across an
early return to ordinary display and across history trimming. Remove it when both its count
and recovery display clear. Register it in `cascadeTables` so pod deletion and Pod
`ClearKind` clean it up. `ForgetCache` drops the cache and its scheduled work. Read each
container’s probe from the cached Pod spec. Keep the historical `crash_loop_onsets` view
for historical analysis.

The kubestore leaf owns deadline scheduling alongside its janitor. Add a Store method
`SetPodSyncState(ctx context.Context, state PodSyncState) error`. Define `PodSyncState`
in kubestore with a watch generation, a live flag and a continuity flag. The Pod kind-sync
owner calls it on watch lifecycle changes, including disarm. It marks a generation live only
after replay or list reconciliation. Continuity is true for a caught-up cookie resume and
false across a gap. Serialize these calls with Pod writes and ignore superseded generations. Use one earliest deadline per
cache. In the serialized writer path, recheck generation, live sync, instance and window
before projecting. Pause expiry while disarmed, stale, resuming or relisting. When a cookie
resume establishes live sync and replay is caught up, process overdue deadlines even when
there was no new Pod body. After an expired cookie or other gap, reconcile the completed
list before releasing holds. A stale callback cannot clear a replacement instance.

Both reconciliation of unchanged relist bodies and timer expiry must bypass
`stmtTouchUnchangedObject` for pods with checkpoints. Write projection changes and notify
the ordinary object and Overview watches without manufacturing container history or changing
Kubernetes resource versions. Include label and detail in the `stmtUpsertObject` comparison
that advances `write_seq`. Use an injected clock and sync signals for deadline tests.

## Reads and build order

1. Implement the transitions, checkpoint lifecycle and deadline projection. Add nullable
   `status_label` and `status_detail` in the cache and kubequery objects view, bump the writer
   version and document in the kubequery prompt that
   `status_reason = 'CrashLoopBackOff'` can carry a pending verdict for the first two crashes. Keep the SQL alignment cleanup in its
   own formatting commit when next editing the `objects` definition in `0001_init.sql`.
2. Extend `ClusterCachedDataObjectStatus` with nullable `label` and `detail` on both reads.
   The object table uses the Collection family, Items kind, collection watch:
   Go `WatchObjectCollection` and `WatchObjectCollectionByNamespaces`, GraphQL
   `clusterCachedDataObjectCollectionWatch`, webview `useClusterCachedDataObjects`.
   The Overview uses the State family, Value kind, state watch:
   Go `WatchOverviewStateByNamespace`, GraphQL `clusterCachedDataOverviewStateWatch`,
   webview `useClusterCachedDataOverviewStateWatch`. Regenerate the desktop bindings.
3. Render the same label, tone and detail in the object table and Overview. Keep counts
   and filters driven by the stored verdict.

## Acceptance cases

- Observe a restartable failure before the first back-off, including a restartable init sidecar.
  Exit, wait, restart and unchanged relist count once. A terminal failure under Never keeps
  its ordinary failing verdict. Exit zero under Always counts once before back-off, while exit
  zero under OnFailure completes normally. A plain init container which exits zero leaves no episode.
- Run a liveness-failing container for 90 seconds on each retry. The third crash turns the
  Overview failing. Further 90-second runs preserve its failing-since time. A ten-minute
  stable run releases it and the next crash starts at one.
- After crash three, run unready for hours. At ten minutes the pod leaves the failing count
  and shows ordinary NotReady (pending). Its next exit opens Recovering · Waiting at one.
- After crash one, lose readiness at 59 seconds. Only a fresh continuous minute clears the label. An
  unprobed retry skips Starting. Move the node clock ahead and behind the cache clock and
  verify the same deadlines. Exercise the mid-loop first-list heuristic and missing evidence.
- Three containers crashing once remain pending. Overlapping failing episodes retain one
  failing-since time, disjoint episodes get separate times, and a sibling image pull failure
  shows `ImagePullBackOff` as the label and names the sibling in the detail. Ordinary startup and readiness loss after an old crash stay ordinary.
- Reopen with a valid cookie and no Pod events, then exercise stale sync, disarming and
  expired-cookie relist with an unchanged body. Verify expiry occurs only after live sync,
  readiness continuity is handled on each path, and obsolete deadlines cannot clear a new
  instance. Cover trimming, deletion, replacement, ClearKind and ForgetCache.
- Verify the SQL back-off filter, old-row fallback, label-only and detail-only updates, and
  deadline-driven changes on both subscriptions and the UI.

## When it lands

Update the [cluster service guide](../../apps/desktop/sidecar/internal/services/cluster/CLAUDE.md)
and [webview guide](../../apps/desktop/src/CLAUDE.md) with the projection and rendering
contracts. Amend the [object status ADR](../../apps/desktop/docs/adr/2026-12-01-judge-each-objects-status-in-the-sidecar.md)
and keep its status **Accepted**. Document the checkpoint in the
[persisted data inventory](../../apps/desktop/docs/persisted-data.md). The landing PR explains
how desktop/v0.1.0-rc.1 users pick up the edited initial schema by clearing their dev cache.
It deletes this spec and closes #1855.
