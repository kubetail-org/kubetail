# Security record — Object log windows, 16 December 2026

**Subject:** a log window can show an object's logs, opened from the dashboard's object page or a
row's menu, as well as a chat's tool call. The host keeps one `Source` per window
(`src-tauri/src/log_windows.rs`): a call, or an object named by its cluster, API version,
resource, kind, namespace, name and uid. `log_window_open` takes the source, and
`log_window_view` answers with it. The window's page tails the object's containers, bound to its
uid (`src/components/logs/log-window/window.tsx`). This record extends the
[log windows](2026-11-04-log-windows.md) review; the decision is still
[a log window belongs to one app window](../adr/2026-11-04-a-log-window-belongs-to-one-app-window-and-the-host-keeps-the-pair.md),
and the living model is [security-model.md](../security-model.md).

## What widens

**An app window's open names more page-chosen text.** An object's seven strings reach the host and
come back to the log window in `log_window_view`. The page draws the object's name and the cluster's
name through `VisibleText`, as it draws a chat's title. The native title is built from the same
bounded, stripped parts as before.

**A log window reads logs with no chat behind it.** Its page holds the same GraphQL surface as an
app window's, as a call's window does.

## What narrows

**An object's window attaches nothing through its app window.** The host refuses its viewport push
and its *Show chat*, so its selection never reaches the paired app window's viewport, which a chat's
send reads, and it cannot steer its app window to a chat. Its page builds no publisher. This bounds
the pair alone: the page keeps `graphql_query`, which forwards any operation, mutations included, as
every window's does.

**An object's window follows only the object it was opened on, as the mirror knows it.** Each read
names the object's uid. The Local Server reads a pod or workload the mirror holds under another uid as
missing, and reads a deleted pod's lines from the file by its uid alone.

## What holds it

- **The command, the capability and the page check are unchanged.** No command or permission is
  added: `log_window_open` takes a source in place of a call's three ids.
- **An object open from an ended page is refused, and a log window cannot open one**
  (`page_an_ended_page_cannot_open_an_object_window`, `page_a_log_window_cannot_open_an_object_window`,
  `a_log_window_command_is_refused_to_the_wrong_kind_of_window`).
- **Each string of an object is bounded**: the cluster id and the uid as a call's ids, 256 bytes, and
  the rest as a title part, 4 KiB (`object_every_bound_is_refused`). An empty uid, which the Local
  Server reads as any object of its name, is refused (`object_with_no_uid_is_refused`).
- **One object has at most one window per app window**, keyed by its cluster and uid whatever else
  the page sends (`object_one_object_has_at_most_one_window`).
- **An object's window attaches nothing through its app window**
  (`object_a_window_on_an_object_reaches_no_chat`).
- **A read bound to a uid resolves that object alone**, at every resolve of a page or a tail
  (`TestASourceBoundToAUIDReadsItsObjectAlone`,
  `TestABoundSourceReadsNothingOfAnObjectRecreatedUnderItsName`). A workload's history in the file
  is read only while the mirror holds it, since the file's chains keep every owner a pod had and name
  no namespace, kind or name to check the uid against (`TestABoundWorkloadReadsNoGonePodOfAnotherName`).
- **The closes apply unchanged**: a cluster change and the app window's destroy close an object's
  window as they close a call's.
- **A reload of the app window ends its page, not its windows.** The ended page sends no command,
  but its log windows stay open, an object's still tailing, until the next subscribe lists them
  (`page_started`).

## Residuals

- **The binding is as fresh as the mirror.** The kubelet serves a pod's log by namespace and name.
  Until the mirror sees a replacement, a read of the old pod reaches the new one's log, labels its
  lines with the old instance, and a tail can file them in the old pod's rows, where a later read
  finds them. An unbound read has the same window.

- **The page chooses the object.** The host does not check that the object exists or that the
  cluster holds it: the page could read the same logs through `graphql_query`.
