# Name a window's cluster by ID in the URL

Answers [#2535](https://github.com/kubetail-org/kubetail/issues/2535). Kubetail Desktop's webview only (`apps/desktop/src/`). Local-Server, the host and their schemas do not change.

## Goal

A window's scope is its cluster, and everything scoped to it (chats, memories, permissions, the cached-data watches) is keyed by the cluster's ID. The `_app` route names the cluster by its kubeconfig context instead, in the `kubeContext` search param. So every view finds the ID by looking the context up in the clusters list (`useActiveCluster`, `clusterForContext`). And a context rename moves an open window to the default cluster.

After this change, the URL holds the cluster's ID. The views that filter by cluster know it as soon as the URL is. A window stays on its cluster record whatever happens to the context's name, and every state it waits in says so.

## What the code does today

- `useActiveKubeContext` (`src/lib/active-kube-context.tsx`) resolves the param against `KubeConfig.contexts`. It falls back to `defaultContext` when there is no param, or when the param names a context that an authoritative list lacks.
- `useActiveCluster` (`src/lib/active-cluster.tsx`) maps the resolved context to its record with `clusterForContext`.
- Four places write the param: `setContext` and `useFixWindowContext` (`active-kube-context.tsx`), the picker's `select` (`components/cluster/cluster-picker/popover.tsx`) and `useInvestigateInChat` (`components/shell/notifications/investigate.ts`).
- Local-Server's discovery is creation-only and keyed by context name (`importKubeconfigContexts`, `local-server/internal/services/cluster/clustersources.go`). A renamed context gets a new record. The old record stays, with `status.source.kubeconfig.isPresent` false and its ID unchanged.

## Design

### The param

**`cluster`, holding the record's `ClusterID`**, replaces `kubeContext` on `_app`. It is validated as a non-empty string and kept by `retainSearchParams`. The webview never builds or parses the ID (`apps/desktop/CLAUDE.md`, *Read contracts*).

**Old URLs need no migration.** Nothing keeps a URL across a restart. The host opens every app window at bare `index.html` (`window_manager.rs`). `window-state.json` holds window frames only (`window_state.rs`). History lives in the webview session.

**A `kubeContext` key is ignored, not removed.** `validateSearch` leaves it out of the typed search, so nothing reads it, and the window resolves as one with no param. The key stays in the address for the window's life: the router is created without strict search (`main.tsx`), so each match's search spreads the raw location's, and every `(prev) => ({ ...prev, … })` write carries an unknown key along. In practice no window carries one: installing an update restarts the app (`installUpdate`, `src/lib/update-offer.ts`), and only a dev reload keeps a running window's URL.

### What the clusters list can say

The fold keeps a record's last row when a later frame names it but cannot be read, and marks its ID unread (`collectionWatchReducer`, `src/lib/graphql/collection-watch.ts`). So "the list holds a row" does not mean "the row is current". `isAuthoritative` counts such a row as held. `ClustersProvider` gains two predicates beside `authoritative` and `absent`:

- `unread(id)`: the list names `id`, and its current row cannot be read. A stale row may still be held.
- `settled`: the list is live, and nothing in it is unread. Every row on show is current.

**A default is chosen only from a settled list.** This is a deliberate step back: a lasting read error on any one record, even a disabled one nobody uses, leaves every new window at *Choose a cluster* until the user picks one. Today the default comes from whatever rows the list holds. The price buys a window that never writes a wrong default for good.

`KubeConfig.defaultClusterID` replaces `defaultContext`, and is empty while the list is not settled. Otherwise a stale row of B that says `isDefault: false`, whose unreadable update made B the default, would let C, the kubeconfig's current context, win, and the fix would write C for good.

**A record is current when it is held and not unread.** Through a reconnect, the held list's last row is shown, but it is not current enough to act on: mutations ride `graphql_query`, apart from the subscription streams, so a turn can start while the clusters watch is still replaying.

### The window's standing

`useActiveCluster` reads the param and becomes the one resolver. `useActiveKubeContext` and `src/lib/active-kube-context.tsx` are deleted.

**Two IDs, for two kinds of consumer.** An ID in the URL is provisional until the list holds its record: on a reload or Back to a stale URL, it can prove absent and be replaced. Eighteen files read `useActiveCluster`, and most of them write, subscribe or act on the ID. So the default stays as it is today, and only views that filter what they show take the provisional ID:

- **`clusterID`**, `cluster`, `cacheID` and `active` keep today's meaning: set once the list holds the record. Through a reconnect the held row keeps them set, as today. Everything that writes, subscribes or acts reads `clusterID`: the outbox and its moves, the log windows' reconciliation (`LogWindowsProvider`, which closes the host's windows on a mismatch), the memory and sandbox-default watches, Settings, and every send.
- **`scopeID`** is the param, else `clusterID`. **`known`** becomes `scopeID` is set, or the list is settled. Settled, not authoritative: an authoritative list can hold a stale row while the default waits, and an open chat would then say it belongs to another cluster when its own may yet be the default. Only the views that filter what they show read these: the chat list (`chat-nav.tsx`), the open chat's scope check (`chat-pane.tsx`) and the dashboard chat tabs (`dashboard-chat-tabs.tsx`). These three read `known` today, and nothing else does.

**`clusterID` can name a cluster the user cannot switch to.** Today it is always a switchable record; after the change it is set at `'disabled'`, `'not-from-kubeconfig'`, `'context-gone'`, `'checking'`, and at `'unreadable'` when a stale row is held. Only the actions that start a turn wait on `ready`. Every other reader of `clusterID` reads, draws or files a draft, and each is fine on such a cluster:

- The cached-data hooks, `overview.ts`, `object-incidents.ts` and the incidents dialog draw what the cluster's cache holds, behind the dashboard's note for its standing.
- The Context panel, `dashboard-chat.tsx` and `routes/chat.tsx` draw the cluster's chats and memories. `ask-about-object.ts` adds a draft under the held record, which the window stays on; the dashboard draws its note in place of the pages that offer it. The chat route's suggestions (`canAsk` in `routes/chat.tsx`) wait on `ready`, as the new-chat box they fill does, so a click never puts text in a box that takes no typing.
- `LogWindowsProvider` keeps the host's windows of the window's cluster, as today. A log window opened on such a cluster reports its own tail failure.

`useActiveCluster` also returns `phase` as today, `standing`, `ready` and `setCluster`. `standing` is one value that each view switches on, so no state waits without saying so.

| `standing` | When | `clusterID` |
| --- | --- | --- |
| `'connecting'` | No clusters snapshot yet, including a watch that failed before one (`phase` `'failed'`), drawn as today. Or the list is not live (reconnecting or failed after a snapshot) and either there is no param, or the held list neither holds the param's record nor names it unread. | undefined |
| `'ready'` | The param's record is current and switchable (`isSwitchable`, `src/lib/kube-config.tsx`). | the param |
| `'disabled'` | The param's record is current and `spec.enabled` is false. | the param |
| `'not-from-kubeconfig'` | The record is current and enabled, and `spec.source.kubeconfig` is null. | the param |
| `'context-gone'` | The record is current, enabled and from the kubeconfig, and `status.source.kubeconfig.isPresent` is false. | the param |
| `'checking'` | The record is current, enabled and from the kubeconfig, and `status.source.kubeconfig` is null: Local-Server has not observed it yet. | the param |
| `'unreadable'` | `unread(param)`, live or held through a reconnect. A stale row may be shown. | the param, if a stale row is held |
| `'gone'` | `absent(param)`. Until the list is settled no fallback can be chosen; once it is, the fix replaces or removes the param. | undefined |
| `'unsettled'` | No param, and the list is live but not settled. | undefined |
| `'none-selected'` | No param, the list is settled and has switchable records, and none is the default. | undefined |
| `'no-clusters'` | No param, and the list is settled with no switchable records. | undefined |

The rows are checked in order, so a disabled record with no kubeconfig source reads `'disabled'`. The rows from `'ready'` to `'checking'` read the held row, so through a reconnect a window keeps its label. With no param and a settled list that has a default, `useActiveCluster` resolves the default's record, and its standing follows the rows above.

**`ready` is `standing === 'ready'` on a live list.** It is what a turn waits on: a held row says what the cluster was, not what it is. `setCluster(id)` replaces `setContext`. It writes the param and leaves `chat` and `namespace` alone.

**`useFixWindowCluster` replaces `useFixWindowContext`.** `AppLayout` calls it once per window, and it writes only from a settled list, with `replace: true`:

- With no param and a default, it writes the default's ID.
- With an absent param and a default, it replaces the param with the default's ID.
- With an absent param and no default, it removes the param. The window then reads `'none-selected'` or `'no-clusters'`.

It never writes while the list is not settled, and never for a param whose record is held, however that record reads.

**A window stays on a record that is not switchable.** The ADR [a window fixes its cluster and never falls back](../../apps/desktop/docs/adr/2026-11-25-a-window-fixes-its-cluster-and-never-falls-back.md) rules out moving a window to a cluster the user did not choose. Its one exception was a cluster leaving the kubeconfig, and that exception came from the context-name param. With the ID in the URL, the exception goes. A rename leaves the window on the old record, which now reads `'context-gone'`. The user picks the new one.

### What each standing draws

The picker is always open to the user. It lists the current, switchable records, dropping unread rows itself. `KubeConfig.contexts` keeps them, so Settings' scope lists do not lose a cluster on a transient read error. The picker marks the window's record as current only at `'ready'`, and writes `cluster=<id>` on a pick. In every standing that waits, the user can pick a cluster explicitly.

| `standing` | Omnibox trigger | Dashboard |
| --- | --- | --- |
| `'connecting'` | *Connecting…* with a spinner, as today | as today |
| `'ready'` | the record's name | its pages |
| `'disabled'` | the name, *Disabled* | *`<name>` is disabled.* |
| `'not-from-kubeconfig'` | the name, *Not from kubeconfig* | *`<name>` has no kubeconfig context.* |
| `'context-gone'` | the name, *Not in kubeconfig* | *`<name>`'s context is no longer in your kubeconfig.* |
| `'checking'` | the name, *Checking…* | *Kubetail is still checking `<name>`.* |
| `'unreadable'` | the held row's name, else *Unknown cluster*; *Can't read* | *Kubetail can't read this cluster's settings.* |
| `'gone'` | *Cluster removed* | *This cluster no longer exists.* |
| `'unsettled'` | *Choose a cluster* | *Kubetail can't read every cluster, so it has not picked one.* |
| `'none-selected'` | *No cluster selected*, as today | as today |
| `'no-clusters'` | *No kubeconfig*, as today | as today |

Each new dashboard note ends as today's `'none-selected'` note does: *Pick one from the cluster menu at the top of the window.*

### Turns wait on `ready`

**Every action that starts a turn requires `ready`**:

- the composer's Send (`canSend` in `chat-composer/composer.tsx`);
- Retry of a held send (`src/lib/chat-outbox.tsx`);
- the transcript's Ask again, Reload and Edit (`chat-transcript/`), which hide when unavailable, as Ask again does today;
- the rewind dialog's confirm, checked when it is pressed, not when the dialog opened.

`known` is not enough: with the ID in the URL it holds before the record arrives, and an open chat's composer follows the messages watch's phase. Neither is `'ready'` alone, which a held row keeps through a reconnect. **Cancel and Discard are never gated**: a running turn can always be stopped, and a held send can always be dropped. A Retry after `ready` returns resends the held send as it left, with its request ID and cluster.

**A draft is filed only under a held record.** The new-chat box files its draft under the cluster's ID (`new:<mode>:<id>`), so text filed under an ID that later proves absent is where no window can reach it. The outbox keys on `clusterID`, never `scopeID`, so:

- The new-chat box takes text only at `'ready'`, and says why before then, as it does today with no cluster.
- A deleted chat's *Start a new one* moves its draft, held edit text included, once its destination is certain: the list holds the window's record, or `standing` is `'none-selected'` or `'no-clusters'`. A held record is a destination even when its row is unread, since the window stays on it. With no cluster the draft moves to the clusterless entry, whose read-only box still shows it, as the ADR [key a new chat's outbox entry by cluster](../../apps/desktop/docs/adr/2026-12-17-key-a-new-chats-outbox-entry-by-cluster.md) promises. Otherwise the button is disabled and the chat's own entry is kept: at `'connecting'`, `'gone'` and `'unsettled'`, and at `'unreadable'` with no held row. Today it is enabled by `known`, which an unverified URL ID would satisfy.
- An open chat's box stays editable: its draft is filed under the chat.

### Settings' Memory

**Memory resolves a picked cluster by ID among every record**, so a disabled cluster whose context is still in the kubeconfig opens there. Today it falls in neither of `useScope`'s lists (`src/lib/cluster-scope.ts`), and Memory says *This cluster is no longer available.* `useScope` does not change: the sandbox panes and folder grants keep their lists and their reset.

- `memory.tsx` looks `picked` up in `useClusters().clusters` when `useScope` lacks it.
- `ScopePicker` takes that record as an extra option, so Base UI always has the picked value among its items and never resets it to *Every cluster*.
- The trigger, the editor and the clear target stay on the picked record until the user picks another, whether it was disabled before Memory opened or while it was open.
- *This cluster is no longer available* stays for an ID that names no record.

### Readers of the context name

`useActiveKubeContext` returns five values today. Each one's readers move as follows:

- `context`: the omnibox (`StatusButton`, `ClusterTrigger`), the picker's current row and the dashboard gate. Each reads `useActiveCluster()`'s `cluster` and `standing`, and its name from `displayName`.
- `active` (the context's cluster entry, for the TLS badge): read from `cluster.status.source.kubeconfig.cluster.entry`.
- `contexts`: the picker, `useInvestigateInChat` and `OutOfScope` (`components/chat/chat-pane.tsx`). They read `useKubeConfig().kubeConfig.contexts`, and `KubeContextInfo` gains `clusterID`, so a row switches by ID. The list keeps unread rows for Settings, so each of the three also checks that its target ID is not unread: the picker omits such a row, and *Investigate in chat* and *Switch to it* are not offered for it.
- `noneSelected` and `phase`: `standing` and `phase` from `useActiveCluster`.
- `setContext`: `setCluster`.

`contextHealth(clusters, context)` is replaced at its two callers by `clusterHealth(record)`, with *Not reached* where there is no record. `clusterForContext` keeps `useScope` as its one caller.

### Writers

| Writer | Today | After |
| --- | --- | --- |
| `setContext` | `kubeContext: name` | `setCluster(id)`: `cluster: id` |
| `useFixWindowContext` | resolved context, `replace` | `useFixWindowCluster`: as above |
| picker `select` | `kubeContext: name`, clears `namespace` and `chat` | `cluster: id`, clears the same |
| `useInvestigateInChat` | `reachable(kubeContext)`, `kubeContext` | `reachable(clusterID)` is "a current, switchable record", checked there, not by filtering `KubeConfig.contexts`; writes `cluster: clusterID` |

`notifications/dialog.tsx` stops reading the selected cluster's context, and passes its ID to `reachable`.

### Reads

No GraphQL operation is added or changed. The window's cluster stays a join over `clusterCollectionWatch` (a collection watch subscription, held by `ClustersProvider`). What changes is the timing of the reads keyed on the window's cluster:

- **The chat list, the open chat's scope check and the dashboard chat tabs** filter on `scopeID` from the first render, before any clusters frame. They read data already watched (`chatsWatch`, unscoped) and start no read of their own.
- **Every watch keyed on the window's cluster keeps today's timing**, since it reads `clusterID`: the Context panel's and Settings' memory watches (Settings falls back to `clusterID`, then the first held record), the new-chat sandbox default, and the cached-data watches through the record's active cache. None subscribes for an ID that may prove absent.

## Tasks

Build in this order, each on green checks (`make lint-desktop vet-desktop test-desktop cover-desktop`). Tasks 1 and 2 land together: neither builds without the other.

1. **The predicates, the param and the resolver.**
   - Add `unread(id)` and `settled` to `ClustersProvider`.
   - Replace `defaultContext` with `defaultClusterID`, empty until `settled`. Add `clusterID` to `KubeContextInfo`.
   - In `_app.tsx`, replace `kubeContext` with `cluster`, and export the validator for the router harness below.
   - Rewrite `useActiveCluster` with `scopeID`, `standing`, `ready` and `setCluster`; `clusterID` keeps its meaning. Add `useFixWindowCluster` beside it and call it from `AppLayout`.
   - Move the chat list, the open chat's scope check and the dashboard chat tabs to `scopeID`.
   - Delete `active-kube-context.tsx` and its test. Move the test's cases into `active-cluster.test.tsx`, rewritten in terms of IDs.
2. **The readers and writers.**
   - Move the omnibox, the picker, `useInvestigateInChat`, the inbox dialog, `OutOfScope` and the dashboard gate off `useActiveKubeContext`.
   - Replace `contextHealth`.
   - Update every test fixture that writes `kubeContext` (`grep -rn kubeContext apps/desktop/src`).
3. **What each standing draws.** The omnibox labels and the dashboard notes.
4. **Turns wait on `ready`.** Gate Send, Retry, Ask again, Reload, Edit and the rewind dialog's confirm, the new-chat box's editing and the chat page's suggestions. Enable *Start a new one* on a held record, `'none-selected'` or `'no-clusters'`. Leave Cancel and Discard alone.
5. **Memory by ID.** The lookup in `memory.tsx` and `ScopePicker`'s extra option.
6. **Docs.** Everything in *When it lands*.

## Acceptance cases

Each case is a test, in the file beside the unit it names. Cluster fixtures that need a null `spec.source.kubeconfig`, a null `status.source.kubeconfig` or an unread row push raw `clusterCollectionWatch` frames: `clusterOf` in `@/test-utils` fills both kubeconfig objects, and `pushClusters` sends the `Bookmark` at once.

**The resolver** (`active-cluster.test.tsx`, with a memory-history router over `_app`'s exported validator, so `useFixWindowCluster` runs against a real location):

- **The ID comes from the URL alone.** With `cluster=<id>` and no clusters frame, `scopeID` is `<id>`, `clusterID` is undefined and `standing` is `'connecting'`.
- **A rename moves no window.** The window is on `cluster=A`, whose context is `staging`. A frame marks A `isPresent: false`, and a new record B arrives with context `stg`. The param stays `A`, `standing` is `'context-gone'`, and the location does not change.
- **A default whose row never arrives.** No param. The list is live, B is named and never read, C is the kubeconfig's current context. Until the assertion, `standing` is `'unsettled'`, the location has no `cluster`, and a pick of C writes `cluster=C`.
- **A default whose current row is unreadable.** No param. B's last row says `isDefault: false`, then a frame names B with no readable row. C is the kubeconfig's current context. Nothing is written while B is unread. When B's row arrives with `isDefault: true`, the param becomes `B`, with `replace`.
- **An absent ID waits for a settled list.** On `cluster=A`, A is absent while B is unread: `standing` is `'gone'`, and the location keeps `cluster=A`. Once B is read, and B is the default, the param becomes `B` with `replace`, and the history length is unchanged.
- **An absent ID with no default removes the param.** On a settled list with switchable records and no default, the location loses `cluster`, keeps `resource`, and `standing` is `'none-selected'`. With no switchable records, it is `'no-clusters'`.
- **An unreadable record holds the window.** On `cluster=A`, a live frame names A with no readable row: `standing` is `'unreadable'`, and nothing is written.
- **A reconnect shows the held row and starts no turn.** A ready A goes through a reconnect: during the replay `standing` stays `'ready'` and `ready` is false; when the replay ends with A switchable, `ready` is true. An A that was unread before the reconnect reads `'unreadable'` throughout the replay.
- **Each reason reads for what it is.** `'disabled'` for `spec.enabled: false`, even with a null source. `'not-from-kubeconfig'` for an enabled record with a null `spec.source.kubeconfig`. `'context-gone'` for `isPresent: false`. `'checking'` for a null `status.source.kubeconfig`.
- **A legacy `kubeContext` key is ignored.** At `/chat?kubeContext=staging&resource=pods` with a default B, `router.state.location.search` ends with `cluster=B` and `resource=pods`, the window resolves B, and the history length is unchanged. With no default, nothing resolves from the key. The test does not assert the key's removal: it stays, unread.

**The views:**

- **The omnibox draws each standing's label.** (`omnibox.test.tsx`)
- **Switch to it is not offered for an unread cluster.** A chat of cluster B, with B's retained row unread, draws its notice without the button. (`chat-pane.test.tsx`)
- **The picker omits an unread row; Settings keeps it.** With B unread, the picker does not list B, while Settings' folder-grant pane, opened on B, keeps B as its target and its form open. (`popover.test.tsx`, `sandbox-folders.test.tsx`)
- **An open chat is not called another cluster's while the default waits.** With no param and a live list holding B's retained row unread, `known` is false, and the chat's notice is not drawn. (`chat-pane.test.tsx`)
- **The dashboard draws each standing's note.** (`dashboard.test.tsx`)
- **The title bar names the chat before any clusters frame.** (`chat-pane.test.tsx`)
- **The chat list and the dashboard chat tabs filter on the param's ID before any clusters frame.** (`chat-nav.test.tsx`, `dashboard-chat-tabs.test.tsx`)
- **A provisional ID closes no log window.** The host's snapshot holds B's log windows, and the URL is a stale `cluster=A`. A proves absent, and the fix replaces it with the default B: B's windows stay open, and `log_window_close_all` is never invoked. (`log-windows.test.tsx`)
- **Switches write the ID.** The picker, *Investigate in chat* and *Switch to it* each write `cluster=<id>`. The picker clears `chat` and `namespace`; *Switch to it* keeps `chat`. (`popover.test.tsx`, `investigate.test.tsx`, `chat-pane.test.tsx`)

**Turns** (each in the suite of the control it drives):

- **Send waits on the record.** The composer draws with a draft before the clusters frame; Send is disabled. A disabled record arrives; Send stays disabled, and the draft stays. (`composer.test.tsx`)
- **The new-chat box takes no text before `'ready'`**, and says why. (`composer.test.tsx`)
- **The chat page's suggestions wait on `ready`.** On a disabled cluster no suggestion adds a draft. (`chat.test.tsx`)
- **Cancel stops a running turn at every standing.** (`composer.test.tsx`)
- **A deleted chat keeps its draft until the destination is held.** The chat list reports the chat deleted before any clusters frame, with a draft and a held edit in its entry. *Start a new one* is disabled, and the entry is kept. When A proves absent and the URL moves to B, the entry is still there. The existing *holds Start a new one until the window has a cluster* test passes unchanged, and on a settled list with no cluster the button moves the draft to the clusterless entry. (`chat-pane.test.tsx`)
- **A held send keeps Discard and gates Retry.** At `'disabled'`, Discard drops the held send and Retry is disabled. When the record turns ready, Retry resends with the held send's request ID and cluster. (`chat-outbox.test.tsx`, `composer.test.tsx`)
- **Ask again, Reload and Edit hide before `ready`.** (`transcript.test.tsx`)
- **The transcript checks readiness on confirm.** Open Edit while `ready`, make the cluster disabled while the dialog is open, and press confirm: no resend is made, and the edited text remains. The transcript owns this check and the resend, so the test drives the transcript. (`transcript.test.tsx`)
- **The rewind dialog disables confirm while unavailable** and keeps the text. (`rewind-dialog.test.tsx`)

**Memory:**

- **The Context panel opens Memory on its cluster's ID**, also when that cluster is disabled. (`context-panel.test.tsx`)
- **Memory opens on a disabled cluster and stays there.** Opened with a disabled cluster's ID whose context is in the kubeconfig, it shows that cluster's memories. Disabling the cluster while Memory is open keeps the trigger, the editor and the clear target on it. (`memory.test.tsx`)
- **No memory watch subscribes before the record is held**, in the Context panel or in Settings. (`context-panel.test.tsx`, `memory.test.tsx`)

## When it lands

- **A new desktop ADR, *A window names its cluster by ID in the URL*.** It records the `cluster` param; that a default is chosen only from a settled list, and the price of that (one unreadable record leaves new windows without a default); the window's standing, and staying on a record that is not switchable; that a turn waits on `ready`; the split between `scopeID` and `clusterID`; that old URLs need no migration, and that a legacy key stays in the address, unread.
  - Add it to `amended_by` of [URL params as window state](../../apps/desktop/docs/adr/2026-08-09-url-params-as-window-state.md), whose `kubeContext` resolution it replaces.
  - Add it to `amended_by` of [a window fixes its cluster and never falls back](../../apps/desktop/docs/adr/2026-11-25-a-window-fixes-its-cluster-and-never-falls-back.md), whose last consequence it reverses.
  - Add it to `amended_by` of [hold a watch's last result at the fold](../../apps/desktop/docs/adr/2026-12-18-hold-a-watchs-last-result-at-the-fold.md), which describes `useActiveKubeContext` on a held list's miss.
  - Repoint the guides' links to the decision.
- **`apps/desktop/src/CLAUDE.md`, *Window state*:** `cluster` replaces `kubeContext`. `useActiveCluster` (`src/lib/active-cluster.tsx`) resolves the param and returns `standing`; `clusterID` is set once the record is held, and only views that filter what they show read `scopeID`; the default comes from a settled list alone; `setCluster` and `useFixWindowCluster` write the param.
- **`components/chat/CLAUDE.md`:** `setCluster` replaces `setContext`. *Switch to it* is offered while the target record is current (not unread) and switchable. Every action that starts a turn waits on `ready`; Cancel and Discard never do. A draft is filed and moved only under a held record.
- **`components/cluster/CLAUDE.md`, *The kubeconfig mirror*:** `defaultClusterID`, empty until the list is settled, and the omnibox's label for each standing.
- **`components/settings/CLAUDE.md`, *Memory*:** a picked cluster resolves by ID among every record, and `ScopePicker` keeps it as an option.
- **`apps/desktop/docs/TODO.md`:** drop *Startup URLs don't reference the active kube context*, which `useFixWindowContext` closed and `useFixWindowCluster` keeps closed.
- No `persisted-data.md` row changes: the URL is not persisted.
