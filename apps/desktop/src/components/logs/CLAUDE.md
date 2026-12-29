# src/components/logs — log views

The log windows, the log viewer and its headless core, and the transcript's log cards (`components/chat/log-cards/`). Also owns `src/lib/`'s `logs-view.ts`, `log-windows.tsx`, `log-window-push.ts`, `log-window-state.ts`, `logs-client.ts`, `log-viewport.ts`, `log-source-filter.ts` and `log-viewer/`. How each card draws in the transcript is in the chat guide ([`../chat/CLAUDE.md`](../chat/CLAUDE.md), *Tool calls*).

## Log windows

**A chat's log view opens in a log window**, from a transcript card's button alone, and nothing moves there from the card. `viewOfCall` (`logs-view.ts`) is those buttons' call → view mapping. → [ADR](../../../docs/adr/2026-12-21-open-a-chats-log-views-only-in-log-windows.md), [ADR: the live card](../../../docs/adr/2026-12-23-draw-the-log-viewer-in-a-chats-newest-live-card.md)

`useViewPlace` (`log-cards/buttons.tsx`) says whether a call's view is in a window or its card. Only a LogsView card gives up its lines while a window shows them: it is one row, whose *Move back to chat* closes the window (`close`).

**`LogWindowsProvider`** (`src/lib/log-windows.tsx`, in `AppLayout`) is the app window's side of the host's pair (`src-tauri/CLAUDE.md`, *Log windows*):

- It subscribes once per mount, each subscribe with a channel of its own (Tauri ends a channel when the host drops the side a subscribe handed it, which a later subscribe does), all folding through one handler. It keeps the **largest page** any subscribe answers, since two can land in either order.
- **Each window's viewport is a mirror kept out of React state** (`createMirror`, `src/lib/log-window-push.ts`): made when a `snapshot` or `opened` first names the window, folded from every push, never replaced while the window lives, and dropped on `closed` or a `snapshot` without it. A `viewport` frame re-renders only what reads the mirror. A mirror keeps its selection array while the push's generation and `selectionRevision` hold.
- **A window shows a chat's call or an object** (`openObject`). `windowOf` names a call's window alone. **`shownViewOf(chatId)` is the view the user was in last**: the chat's window with the highest `focusSeq`, or its live card, which claims (`claimView`) on each press, focus or key inside and holds until a window's `focusSeq` passes the highest as it claimed, or its viewer unmounts. Buttons that open a window are disabled until `ready`: page and cluster known.
- **Opens and closes go through one queue**, each after the last settles. An open names its source and nothing else, and is dropped at its turn off the held cluster.
- **The held cluster** is the last defined `clusterID` since the page; the first is held with no close, and a later different one queues `log_window_close_all`. The windows are checked against the held cluster once per snapshot and once per page, and a window on another cluster queues a close too. An undefined `clusterID` changes nothing.

## The log window's page

`log-window/window.tsx` asks the host `log_window_view` once per mount. A call's page joins its three watches into one state (`callWindowState`) for the body, footer and title; an object's tails all its containers, bound to its uid, and pushes no viewport, as no chat reads it.

- A watch's fold holds its last result, so the viewer outlives a reconnect; a refused replay drops it.
- **The user's grep and filters ride in the URL** (`routes/logs-window.tsx`, replaced), the grep over the action's, so a reload keeps them. → [ADR](../../../docs/adr/2026-12-26-keep-what-the-user-applies-in-a-log-window-in-its-url.md) Timestamp choices last as long as the page; one equal to its saved setting is dropped.
- **It pushes its viewport** (`createViewportPublisher`) through `log_window_viewport`, stamped with the answer's `generation`. The handle and the publisher live in `CallPaired`, above the viewer a notice unmounts.
- A push carries whole selected lines, at most 50 within 192 KiB of UTF-8 (`cutSelection`), the whole `selectedCount`, and a `selectionRevision` that steps on each new selection array. One is in flight at a time; a change to the selection, the count or the grep goes on the next frame, the rest after 250 ms, and `blur` sends at once. A refused push is reported and not resent.
- `LogsWindowBar` names the sources (cluster and `LogsViewDetails` in a popover), holds `toolbarSlot`, a call's with *Move back to chat* (`move-back-button.tsx`); no `AppMenu` or view header. `LogsWindowFooter` draws `onFeed` through `LogFeedStatus`, as the live card's footer does, and a call's chat link.

## The log viewer

`log-viewer/index.ts` exports what the transcript's cards share; nothing outside imports a part.

- **Its client is built once per mount**, in a `useState` initializer, by **`createLogsClient(urql, clusterId, action)`** (`src/lib/logs-client.ts`, the one place the app makes a `Client`). `logsFetch` runs with `requestPolicy: 'network-only'`, since a page's variables repeat. A tail Local-Server could not open calls `onFailed`.
- Cursors pass through as Local-Server wrote them. `scopeInput` builds the `LogsScopeInput` field by field, since the action carries `__typename`s. It lands at the action's `openAt` on mount only. A line's time is written by `src/lib/timestamp-format.ts` in `useTimestampStyle()`: the app's, or the viewer's `timestampChoices`.
- **The toolbar's grep box replaces the action's grep**. A submitted pattern is checked with a one-line read through a client built with it, since Local-Server compiles a grep before it reads. Accepted, the viewer swaps to that client and reports it through `onGrepApplied` and the viewport's `grep`, so the chat's snapshot names the grep in effect. Refused, the reason shows at the box and the view stays.
- **The source filter** (`source-filter.tsx`) offers what `logsStreamCollectionWatch` lists past the action's own filters, which stay. One frame's checks build one client; the last rows stay drawn until it reads.
- The dot colour is inline (no CSS name built from cluster text). A line's `gap` notice sits in the same row (one more `LOG_ROW_PX` in `estimateRowHeight`), its names through `VisibleText`.
- **Keys go on the scroller, never `document`**, so a page can hold two viewers. Enter/Space on a cell are taken in the capture phase, before the scroller's intent reader would read Space as scroll-to-bottom. A refused copy goes to `reportError` as `render`.
- A failed page or follow is drawn, not reported: `errorReportExchange` has reported it.
- It writes what is on screen to the window's one **`LogViewportHandle`** (`src/lib/log-viewport.ts`), and the empty viewport on unmount.
- **On a live card (`log-cards/live.tsx`) `takesWheel` is false until the user enters the box**: a cover beside the scroller (`lines-cover.tsx`) leaves the wheel to the chat and hands a press to the button under it, or else focuses the scroller on release, so a press that enters leaves the tail following. A popover is portaled, so the box tells its events from React's bubbling, never `contains`.

## The viewer's library

**`src/lib/log-viewer/` is the viewer's headless core**; its `README.md` is the whole statement. → [ADR: a log read is a window over a range](../../../docs/adr/2026-10-23-a-log-read-is-a-window-over-a-range.md), [ADR: a bounded log window reads its dropped lines back](../../../docs/adr/2026-10-24-a-bounded-log-window-reads-dropped-lines-back.md).

- **Cursors are opaque**; a held cursor's repeat is dropped unless its batch has a hole at its stamp.
- `LogWindow` (`window.ts`) is React-free. **It is bounded at `maxLines`**: a page past it drops lines at one edge, never on screen, and that edge reads them back from a *seam*. A dropped key comes back on another line, so the selection prunes to `firstKey`..`firstKey + count` in a layout effect. `window.test.ts` ends in a seeded walk over `FakeClient` that checks the rules after every step.
- `LogViewerCore` reads intent off wheel, key, pointer and touch events, never a scroll event alone. Readers take its `CoreStore` through `useCoreFields`, so they re-render only for the fields they draw.
- `FakeClient` is the tests' client; `index.ts` does not export it, and nothing in the app imports it.
- **The directory imports `react`, `@tanstack/react-virtual` and its own files, nothing else** — no `@/`, no relative import out — and knows nothing of columns, the viewport, GraphQL or the error bus.
