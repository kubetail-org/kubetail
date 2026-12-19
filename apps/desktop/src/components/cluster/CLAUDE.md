# src/components/cluster — the cluster's controls

The context omnibox (in `components/shell/`) and what it opens: the cluster picker, the status popover and the sync panel; and memory. Also owns `src/lib/`'s `cluster-health.ts`, `cluster-diagnostics.ts`, `cluster-mutations.ts`, `cluster-writes.tsx`, `kube-config.tsx`, `memories.tsx`, `custom-instructions.ts` and `memory-writes.ts`.

## The context omnibox

The **context omnibox** (`components/shell/context-omnibox/`) is the cluster chip (the `StatusButton` and the picker's trigger, each with its own hover), then the Chat and Dashboard tabs, icons named in tooltips. The pill is as wide as its content, up to the bar's middle column, which takes all the room the bar's ends leave; the `@container` is a wrapper filling that column. The 12px after the name closes to 4px before the name truncates against the tabs: the chip is `shrink-0 max-w-full` beside a spacer, and plain flex shrinking would truncate the name early. The tabs are router `Link`s, so each mode is a deep-linkable route and `retainSearchParams` keeps the window's params across the switch. Hit areas cover the pill's padding and gaps, so every press lands on a control. → [ADR: the omnibox is the cluster picker](../../../docs/adr/2026-10-29-the-omnibox-is-the-cluster-picker.md).

- **The trigger opens `ClusterPicker`** through **`OmniboxPopover`**, kept in `WindowFrame`. It lists the read, switchable records with `clusterHealth`'s verdict (`src/lib/cluster-health.ts`), marking the window's only at `ready`. The trigger words every `standing`. *Manage clusters…* in its footer is the one way to the Clusters dialog.
- **Syncing is a flag on `Health` beside its tone**, never a tone: tones rank by severity. Every syncing state draws `SyncingIcon` (`primitives/`), a turning arrow. `drawnTone` colours it: neutral at `ok`, since green says caught up. `local-server/graph/cluster-cache-health-reasons.json` lists every health reason; `cluster-health.test.ts` fails on one read as *Degraded*.
- **The "Unverified TLS" badge** (`unverified-tls-badge.tsx`) rides beside the cluster it is about, on the trigger and on each picker row — the one way the app says a connection goes unverified.
- `HistoryNav` walks router history via `__TSR_index` through `useSyncExternalStore`.

## The status popover

`ClusterStatusPopover` (`cluster-status/`) is a glance. **Every value is always drawn, a dash for a missing one.**

- **It shares the Clusters dialog's streams** (the hooks in `src/lib/cluster-diagnostics.ts`), its sync wording (`syncReason`, `countLabel`, `src/lib/cluster-health.ts`) and its components (`RelativeTime`, `Countdown`, `RetryButton`, `DataRateSparkline`). The schedule state watch (`useClusterScheduleStateWatch`) is read once, in `ClusterStatus`, and handed down. The history stays in the Clusters dialog.
- **A `Stale` sync's alert takes the warning colour**: `Alert` has no warning variant.
- **Size.** It hangs from the omnibox, at least 320px wide and as tall as its content. When the window is shorter, the alerts and sections scroll between a fixed header and footer, so a long message never hides the footer's buttons.
- **`clusterDetail` is how the Clusters dialog opens with state** (*View details* calls `openDialog('clusters', { clusterId, pane })`): `ClusterSyncPanel` reads it once as it mounts, opens that row's pane and scrolls to it, and every other open clears it.

## Cluster writes

**`useClusterWrites` (`src/lib/cluster-writes.tsx`) is every view's one way to write a cluster's enabled flag and the default.** A row's controls are held while a write to it is in flight, so Local-Server takes its writes in order, and every default control while any default write is; a released control draws the watch's value, so pressing it again retries. A row draws its cluster's refused write until the next write to it or a settled list shows the value. Each write taken keeps the flags Local-Server set (a disable clears the default; a pick, every other row's) until a settled list shows them. `useFixWindowCluster` waits on `settled`, and onboarding's finish while the list is settled.

## The kubeconfig mirror

`KubeConfig.defaultClusterID` is the usable default cluster's ID, else `current-context`'s; `''` without one or until the list is settled → [ADR](../../../docs/adr/2026-12-19-a-window-names-its-cluster-by-id-in-the-url.md).

**Local-Server mirrors the kubeconfig and draws no verdicts over it.** `status.source.kubeconfig.cluster` is `{ name, entry }` (`entry`: `server`, `insecureSkipTLSVerify`; null when undefined). `user` is the name alone — an authInfo entry holds credentials. **`tlsUnverifiedReason` in `src/lib/kube-config.tsx` is the one place that derives the badge**; a second inline copy is how the plain-`http` arm goes missing. → [ADR: status mirrors the kubeconfig](../../../docs/adr/2026-09-03-status-mirrors-the-kubeconfig.md).

## Memory

`useMemories(clusterID)` (`src/lib/memories.tsx`) lists the cluster's own first, then every cluster's, each by name — the model's order. It is `unshared`: Settings' Memory tab and chat's Context panel can watch one cluster at once. Settings' Memory tab draws `custom-instructions.tsx` and `memory-list.tsx` for one scope. → [ADR: memory is rows](../../../docs/adr/2026-09-24-memory-is-rows-scoped-to-a-cluster-or-every-cluster.md), [memory](../../../docs/security/2026-09-24-memory.md).

- The list draws bodies as plain text, never markdown, and never shows a name. The name stays a slug because it is the model's key: a new memory's is derived from its body, unique in the cluster, and the editor checks the body's size itself (`memory-writes.ts`).
- Cmd/Ctrl+Enter or blur saves, Escape discards; both keys are left to an IME while it composes. The box is read-only while its save is in flight, and an editor closes only once its save lands or it is discarded, so a refused draft stays open beside the next memory's.
- The editor holds its draft fixed against the watch. Saving one of Kubetail's memories makes it the user's, which the editor says; Cmd/Ctrl+Enter saves one even unchanged, adopting it, and a blur never does. Each delete confirms.
- The custom instructions are one stored text per scope, saved as a memory is, never on a pause. *Saved* shows only once the save lands; a refusal shows why.
