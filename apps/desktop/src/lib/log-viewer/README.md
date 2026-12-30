# The log viewer's library

The headless part of the log viewer: what feeds it, the lines it holds, the window that
decides what every event does, and the core that puts the window behind a scroller. Nothing
here draws a row.

## The contract

`types.ts` is the seam between the window and whatever feeds it. A `Client` has two methods:

- `fetch(query)` answers a `Page`. The query is one of six kinds: `First` and `Last` read from
  an end, `At` reads `limit` lines either side of a moment, and `Continue` reads on from a page's
  edge, past each line in `seen` for its instance. `Until` reads the `limit` newest lines at or
  before a moment, each instance in `seen` strictly before its line, and `Since` the `limit`
  oldest at or after it, each instance in `seen` strictly past its line; an instance with no
  line reads from the moment, inclusive. A page is its lines oldest first, its
  `edges` (`prev`, `next` and `follow`, each a cursor or null), its `notices`, each a `code`
  and a `message`, and `excluded`, every exclusion in effect. A query's `excluded` is the
  exclusions it sends, each an `Exclusion`'s opaque `token`; absent sends none.
- `tail(cursor, seen, excluded, onFrame, onFailed)` sends a view's lines as they are written,
  from a page's `next` or `follow`: `Line`, `Notice`, and `Ended`, the last frame, with its `code`
  and a `reason` for people. `excluded()` answers the view's exclusions as they stand, as tokens.
  The tail calls it on open and on each reconnect, and reads no instance it names.

**A cursor is opaque.** The client writes every one; the library reads none and passes each
back as it came. A line's cursor names it, and a line whose cursor is held is a repeat, dropped,
unless its batch gives its timestamp again with a hole: then it takes the held line's place and
key, and adds no row.
A page cursor names where the page that way goes on. A line's cursor travels only in `seen`.

The types mirror the wire's `LogRecord`, `LogsFetchResult`, `LogNotice`, `LogExclusion` and
`LogsTailFrame` field for field. `LogLine.truncatedBytes` is what the server cut off the message, 0
when whole. `stream.instance` is opaque and names one start of a container: a restart changes it.
It is null where a line names no instance. An instance is its container and `instance` together
(`instanceKey`), since two containers' runtimes may report one id.

**An exclusion is a container instance the view stopped reading.** A page that excludes one keeps
its lines up to where its read stopped, names it in `excluded`, and says so in a `stream-excluded`
notice. A follow hands out no list: its `stream-excluded` notice carries the exclusion. A page or
a follow sent with an exclusion reads nothing of its instance, even once it works.

**A line may carry a hole.** `LogLine.gap` is the stamps of the last known line before a range of
its stream that neither the cluster nor the log cache holds, and of the first known line past it;
null when none. Local-Server puts it on the first line past the hole that the view passes, so a repeat dropped by
cursor drops nothing new. A read that gives a timestamp again after a rotation puts a hole on its
oldest line and may reuse held cursors. So a line with a hole is never dropped: it replaces the
line held under its cursor, and so does each other line of its instance at that timestamp in the
same batch. Nothing is remembered across batches: when a page boundary splits a timestamp given
again, the lines of it on the other page keep their held versions until the view is read again.
A held line at that timestamp whose cursor no new line reuses stays: it was in the log, and the
hole marks that the timestamp changed. The library holds the hole as part of the line and draws
nothing of it.

### The edges

*The live end* is `follow`: set on a page that read every stream to its end, in place of `next`.
A page from it polls for lines written since, and a follow opens there.

| Query | `prev` | `next` | `follow` |
| --- | --- | --- | --- |
| `First` | null | set when a line lies newer | *the live end* when `next` is null |
| `Last` | set when a line lies older | null | *the live end* |
| `At` | as `Last`, from the moment back | as `First`, from the moment on | as `First` |
| `Until` | as `Last`, from the moment back | ignored | ignored |
| `Since` | ignored | as `First`, from the moment on | as `First` |
| `Continue` from `prev` | as `Last`, back from the cursor | ignored | ignored |
| `Continue` from `next` or `follow` | ignored | as `First`, on from the cursor | as `First` |

- **The window reads an edge off its strings.** The before edge has more while `prev` is set.
  After, a page with no line and a `next` is a read that spent its budget, read on by hand; an
  empty poll of the live end spent nothing.
- **Every `Continue` from the after edge sends `seen`**, the newest line held of each instance,
  followed or not, and so does a `Since`; one from the before edge sends `seen: null`. The server
  keeps the newer of an instance's line and the cursor's own, so a line it already passed is
  harmless. **`Until` is the one page from the before edge that sends `seen`**: the oldest line
  held of each instance. Its `prev` carries those lines on, so every `Continue` back from it
  keeps each instance before its line. A restart starts a new instance, so the earlier one keeps
  its own line in `seen`.
- A page or a follow that goes on from an edge misses no line. It may send again lines at or past
  it, which the window drops by cursor.
- A page going on from the after edge may hold a line stamped older than one held, from a stream
  whose clock runs behind. It is drawn where it lands, as a follow's out-of-order line is.
- A follow's lines arrive per stream, not merged: two containers' lines can interleave out of
  time order. A `Notice` frame shows as a page's notice does. Nothing comes after `Ended`.

## The window

`LogWindow` (`window.ts`) is a class with no React in it. It holds the lines (`lines.ts`, over
the keyed deque in `double-tailed-array.ts`), both edges, the pin, the pause, where the after
edge resumes (the last page's `next`, else its `follow`), the newest line of each instance and
each edge's seam.
Each event changes that state and answers an `Effect` for the scroller: `none`, `hold` (keep the
first visible row in place), `shift` (move the scroll as far as that row moved, from where the
user left it, so a scroll in flight still lands), `toEnd`, or `toKey`. It publishes a `CoreState`
through `subscribe` and `getSnapshot`, `useSyncExternalStore`'s shape.

Its rules, one each:

- **Keys are stable.** Key 0 is where the view landed, and neither a prepend nor a drop changes
  the key of a line held. A dropped key comes back on another line at the next add that way, so
  anything holding a key lets it go once no line holds it (`firstKey` and `length` say which are held).
- **The window is bounded.** Each page or batch that takes it past `maxLines` ends with a drop at
  one edge: the before edge while following, else the edge the page did not add to. A drop never
  takes the visible range or `loadMoreThreshold + 1` lines past it, so it can fall short. While
  following the range is the end, where the core keeps the view. A batch taken once the view
  is no longer at the end — by a pause, a scroll up, a page, the follow's close or failure, or
  the flush of what a draining follow sent — drops before and answers a shift, or a page's hold. The window holds the range by
  its keys, so a prepend or a drop leaves it on the same lines. A drop clears its edge's ticket and cursor;
  one after also unpins and rebuilds the newest line of each instance from what it kept.
- **A dropped edge reads back from a moment.** A drop folds its lines' farthest stamp into the
  edge's *seam*: the newest dropped before, the oldest dropped after, never moving it back, since
  lines are held in arrival order. While a seam is set that edge pages with an `Until` or a
  `Since` at it, and the page's own cursor replaces it. Each instance's held lines stay one run
  of its log, so its oldest and newest held lines are enough to read back without a repeat.
  → [ADR: a bounded log window reads its dropped lines back](../../../docs/adr/2026-10-24-a-bounded-log-window-reads-dropped-lines-back.md)
- **Only a `Tail` landing pins**, and only with `pinToEnd`. After that the pin is the user's
  hand: a scroll up or a pointer down on the lines unpins, and a scroll to the bottom pins once
  the page it asks for finds no more.
- **Following is derived**: landed, pinned, not paused, not ended. A pause or a scroll up that
  stops the following leaves the follow *draining* until it closes: its lines and notices land
  as though followed, since they go on from the window's end, and a line sent before the notice
  that excludes its instance would be read by nothing else. A page after or a drop at the after
  edge moves that end, and ends the draining. Any other line or notice that arrives while not
  following is dropped: the page that comes next reads the line from `resume` and tries the
  instance again. An `Ended`, whatever its code and following or not, stops the follow and
  leaves the rest usable: both edges page as they did, and the next landing follows again.
- **A window that is not following is behind**: its after edge always has more. A paused one
  asks for nothing after.
- **A page of repeats reads on** at once; a page with no line that has a page on is a spent
  budget the user reads on from by hand. Both read `prev` or `next` alone.
- **The follow opens at `resume`**, with `seen`, and a frame never moves `resume`: the page after
  a follow goes on from the page that pinned it, past every line the follow brought.
- **A notice is held once per code and message**, a page's and a `Notice` frame's alike. A
  landing starts the list over.
- **The exclusions last one browsing session, which a landing starts.** The window holds the union
  of every page's `excluded` and every follow notice's `exclusion`, one per instance, the first
  seen, and sends it with every page and follow; a landing sends none, so every instance is tried
  again. A line of an excluded instance that arrives after the window held its exclusion, in a
  page or a follow, is dropped. The set is an `ExclusionSet`, which the inline card's read holds
  too. → [The contract, G31 and G32](../../../../../local-server/internal/services/logs/README.md#g31-exclusions-travel-with-the-view)
- **A follow's frame counts as it arrives.** `followReceived` joins a notice and its exclusion at
  once, and checks a line against the exclusions as they stand then. The lines kept and the end
  wait to be taken as one batch: by `followFlushed`, once per animation frame, which goes to the
  end, or first by whatever stops the following (a pause, a scroll up, a page, `followClosed`),
  which stays. So a follow that closes before the flush loses no line, no exclusion and no end.
  A page that takes the batch early splits it, so the holes of the lines it took count for the
  rest of the frame's batch too. A line with a hole replaces one under its cursor earlier in its
  own batch, as it does a held one.
- **One page per edge is in flight**, named by a ticket. A stale ticket's page changes nothing.
  Each edge in the state reads `loading` while it has more and a page that way holds a ticket.
- **A refused follow unpins**, whether `follow` throws or calls `onFailed` later, so the next
  scroll to the bottom tries again through a page.

## The core

`LogViewerCore` (`core.tsx`) is a React component with a render function as its child. It
renders the scroller, a focusable `div` with its own overflow, and hands the render function
`CoreRows`: the rows on screen, each with its key, line and `start`, the sizer's `totalSize`,
both edges, `loadMore` for an edge row's button, and `scrollIntoView` for the selection's
arrow keys. It decides nothing about lines; it tells the window what the DOM and the client
did and performs what the window answers.

- **One landing, one window.** Each landing — the mount, `jumpTo`, `retry`, a new `client` — is
  a fresh window, scroller and `@tanstack/react-virtual` virtualizer. Loading ends a frame
  after the landing settles.
- **`maxLines` bounds the window**, 5000 by default, handed to it with `loadMoreThreshold`. The
  virtualizer's keys run from the snapshot's `firstKey`, so a drop moves them with the count in
  one commit, and a kept row keeps its measured size. A key a drop freed comes back on another
  line with the old row's size as its estimate, until that row measures.
- **Paging follows the visible range**, once loading has ended and while no re-measure is in
  flight. A page that landed holds its edge until the next frame; a page of repeats reads on.
- **The follow is open exactly while the window follows**, its frames handed over once per
  animation frame, or after 250 ms when no frame comes.
- **Intent comes from input events.** A scroll is the user's within 150 ms of a wheel or a
  scrolling key on the scroller, or while a pointer or a touch is down on it, and a pointer down,
  a wheel up or an up key unpins by itself. A user's scroll that ends at the bottom never
  unpins, so a clamp or a re-measure during a trackpad's momentum leaves the pin; a touch drag
  up unpins only once it leaves the bottom. Only the pin is read off it.
- **Answers are state**, so each brings its own commit, performed in the layout effect after
  it: a hold keeps the first visible row by its key, a shift moves the scroll as far as that
  row moved from where the user's scrolls left it, never from a clamp the commit made as the
  content shrank, `toEnd`, and `toKey` through
  `scrollToIndex`. While following, every commit that changes the sizer and every resize keeps
  the end in view.
- **The store** (`createCoreStore`) is where the core publishes the window's `CoreState`. A
  parent holds it and reads it with `useCoreFields`, which re-renders only when a field it names
  moves: the visible range moves the state on every row scrolled past. Each landing writes it
  before its first paint.
- **`scrollerRef`** gets each landing's scroller, a callback since each landing mounts a new
  one, for a caller that reads its size or its sideways scroll. It is the DOM node and nothing
  else: the core still knows no columns.

## The fake

`FakeClient` (`fake-client.ts`) is a `Client` over a log it invents, for the tests. It writes its history `spacingMs` apart (a
millisecond by default) from weighted streams, grows by `append` (its lines spaced apart if asked) or at a `rate`, and models what
the wire does to a viewer: a live end `repeat` lines back, `seen` read per instance, a follow that
sends per stream, latency (`delayMs`), holes (`gaps`) and cuts (`truncate`) on chosen lines, and
`failNext`, `emptyNext`, `skip` (a `stream-skipped` notice), `exclude` (a page's `excluded`, and a
follow's `stream-excluded` notice) and `endFollows` (an `Ended` with its code). `index.ts` leaves it out: import it by its file.

## The boundary

This directory imports `react`, `@tanstack/react-virtual` and its own files, and nothing else:
no `@/` import, and no relative import that leaves it. It knows lines, cursors and anchors, and nothing about columns, the viewport,
GraphQL or the error bus.
