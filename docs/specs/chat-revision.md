# Chat revision

Answers [#1873](https://github.com/kubetail-org/kubetail/issues/1873).

## Goal

An accepted send into an open chat always settles, whatever another window does to its answer.

Today the send stays `awaiting` until the messages watch shows the answer's id, or until the snapshot of a connection opened after the send lacks it (`awaitedBeforeWatch` in `chat-pane.tsx`). When another window rewinds past the answer before this window sees it, on the same connection, neither happens. Send, Reload and Edit stay disabled until the pane is reopened or the transport reconnects. Three paths lead there:

- The mutation's response arrives after the rewind's frames.
- The answer's `Added` and `Deleted` fold into one batch.
- The answer is committed and rewound between two of the sidecar's reads, so no frame names it.

Each chat gets a revision. The client can then tell that the transcript it holds was read after a send's commit.

## The rule

An `awaiting` send is over when the watch holds its answer, or when the watch holds a complete read at or past the revision the answer was committed at and that read lacks it.

A read is complete only when the webview folded every frame of it. A fold that dropped a change holds no revision, so it settles a send by the answer's presence alone.

## The read

The change is to one read. Its contract stays a **collection watch**: family collection, kind item, a subscription.

| Surface | Name |
| --- | --- |
| Go | `WatchMessageCollection` |
| GraphQL | `chatMessageCollectionWatch`, frame `ChatMessageCollectionWatchFrame` |
| Webview | `ChatMessageCollectionWatch`, read through `useChatMessages` |

The contract itself gains one allowance, for every collection watch: **a publisher may send a `Bookmark` again after a later read, and a `Bookmark` may carry a revision.** The first `Bookmark` still ends the snapshot. A later one adds no loading boundary; the subscriber folds it away and keeps its revision. The messages watch is the one publisher that uses the allowance.

## Design

### Sidecar

1. **A chat carries a `revision`**: `chats.revision`, an integer that starts at 0. Every transaction that inserts or deletes a message row of the chat adds one to it, once. Those are a send, a notice turn and a resend; a resend deletes and inserts in one transaction, so it adds one. The revision is not a field of `Chat`, so the chat list's watch sends nothing for it.
2. **A message carries the revision it was committed at**: `messages.commit_revision`, set at insert and never written again. A turn's question and answer carry the same one. GraphQL exposes it as `ChatMessage.commitRevision: Int!`, so `chatSend` and `chatResend` return it with the answer, and a `requestID` replay returns the stored one.
3. **A transcript read returns the chat's revision with its messages**, from the one read transaction `transcript` already runs.
4. **`ChatMessageCollectionWatchFrame` gains `revision: Int`**, set on a `Bookmark` and null on every other frame. The snapshot's `Bookmark` carries the revision of the read it closes. After a later read, the watch sends the read's frames and then, when the read's revision is past the last one it sent, a `Bookmark` at that revision. It sends that `Bookmark` when the diff is empty too. A `Bookmark` then means: every frame of a read at this revision has been sent.
5. **A watch's revision never goes down.** A chat whose row is gone reads as no messages at the revision the watch last sent, 0 when it has sent none.

`deltafold` does not change: the pump sends the later `Bookmark` frames itself. The pump takes its read as a parameter, so a test can hand it two reads that differ in revision alone.

### Webview

1. **`collectionWatchReducer` keeps the last `Bookmark`'s revision** in its state, null until a `Bookmark` carries one. A reconnect folds onto nothing, so it is null again until the new snapshot's `Bookmark`.
2. **A dropped change costs the fold its revision.** The reducer drops a change that carries no item, which a nested non-null field's error produces. From that change on the state says so (`dropped`), and its revision is null whatever `Bookmark` follows: the item the fold lacks may be the awaited answer. Only a new stream's snapshot clears it.
3. **`useChatMessages` opens its stream again when its fold has dropped a change**, through a `reopen` that `useFoldedSubscription` returns, which moves the unshared instance's key. The replay folds onto nothing. It reopens once: a replay that drops a change too is left as it is, with no revision. The reopen is available again once a snapshot reaches its `Bookmark` with no change dropped, never as soon as a stream opens, so a later drop in the same pane recovers too. A transcript the sidecar cannot serve then leaves the send `awaiting`, and never reopens in a loop.
4. **`useChatMessages` returns `revision`** in place of `generation`.
5. **`awaiting` holds the answer's `id` and its `commitRevision`**, both from the mutation's response.
6. **`settle(messages, revision)` applies the rule**: the send is over when `messages` holds the id, or when `revision` is at or past the send's `commitRevision`. It is tried whenever the send, the messages or the revision change, so a response that arrives after the frames settles on the revision already held.
7. **`awaitedBeforeWatch` and its per-`generation` state go**, from `chat-pane.tsx` and the composer's props. A new connection's snapshot `Bookmark` carries a revision at or past any accepted commit, so the one rule covers a reconnect.

### Where this differs from the issue

Both differences narrow the issue's proposal. The rule and the wire fields are as proposed.

- **The revision moves when a message row comes or goes, not on each update to an answer.** The rule orders a read against a commit, which an insert alone decides. An answer in flight is also served from memory (`overlay`), so no counter of writes could stand for the transcript's content.
- **A later `Bookmark` is sent only when the revision moved**, not after every read. A streaming answer is a re-read per chunk, and a `Bookmark` per chunk would double the watch's frames for nothing the rule reads.

### Traps

- **The revision rides the `Bookmark`, never an item's frame.** Frames are reduced in batches, and a batch can end partway through a read. A revision on each frame would let a send settle before its answer's `Added` arrives.
- **The `Bookmark` follows the read's frames, and is sent when there are none.** An answer that came and went between two reads is named by no frame: the diff holds the rewind's `Deleted` frames and the replacement question and answer, then the `Bookmark` that settles the send. No write leaves an empty diff at a newer revision today, since every bump inserts rows. The watch sends that `Bookmark` all the same, so what a `Bookmark` means never depends on the diff.
- **A `Bookmark` proves absence only to a fold that kept every frame.** The reducer drops a change with no item, and the `Bookmark` after it arrives as usual.
- **The bump and the insert share a transaction with the read's two statements on the other side.** A read that sees a revision sees every row committed at or before it.
- **`ChatMessage` stays comparable.** `CommitRevision` is an integer, never a pointer.
- **Both columns go in `0001_init.sql`**, since `desktop/v0.1.0` has not shipped.

## Not in scope

- A revision on the chat list's watch or on any other collection watch.
- Asking the sidecar for a fresh snapshot when an answer is missing. A rewind is a `chatResend`, which starts a turn, so a re-read gated on no turn in flight waits for the other window's answer, and a single re-read can be raced by the next rewind.
- A send left `awaiting` in a chat that is then deleted. Its pane draws the deleted notice, and the entry's key names nothing.

## Tasks

Each is one PR into `wip/chat-revision`, built in this order. The webview ignores the new fields until task 2, so task 1 stands alone.

| # | Task | Status | PR |
| --- | --- | --- | --- |
| 1 | Sidecar: the two columns, the bump, the read's revision, the frame's `revision`, `commitRevision` on the wire, `make generate-desktop` | Planned | — |
| 2 | Webview: the reducer's revision and `dropped`, `useFoldedSubscription`'s `reopen`, `useChatMessages`, the outbox's `awaiting` and `settle`, and the removal of `awaitedBeforeWatch` | Planned | — |

Each task updates the guides its change makes untrue, from *When it lands*.

## Acceptance cases

Sidecar, in `agent/chat`:

- A send adds one to the chat's revision, and its question and answer carry that revision.
- A resend adds one.
- A send is accepted, its turn ends and a second send commits. A replay of the first `requestID`, its answer still in the transcript, returns that answer's own `commitRevision` and leaves the chat's revision as it was.
- The snapshot's `Bookmark` carries the read's revision.
- A send and a resend past its answer land between two reads. The watch sends the replacement question and answer as `Added`, no frame naming the rewound answer, then a `Bookmark` at the newer revision, after those frames.
- The pump, handed two reads with the same messages and a newer revision, sends the `Bookmark` alone.
- A streamed chunk sends its `Modified` and no `Bookmark`.
- The watch of a deleted chat sends each `Deleted` and no lower revision.

Webview:

- A batch folds an answer's `Added` and `Deleted` and the read's `Bookmark`, and the send settles.
- A batch ends before the read's `Bookmark` and lacks the answer, with the last `Bookmark` below the commit's revision: the send stays `awaiting`.
- A batch ends before the read's `Bookmark` and holds the answer: the send settles.
- A `Bookmark` at the commit's revision, with no frame for the answer, settles the send.
- A `Bookmark` below the commit's revision leaves the send `awaiting`.
- The rewind's frames and its `Bookmark` fold while the send is still `sending`. The mutation's response then arrives, and the send goes to `idle` with no further frame.
- The answer's `Added` arrives with a null message, then a `Bookmark` at the commit's revision: the send stays `awaiting`, and the stream opens again. The replay delivers the answer, and the send settles.
- A replay that drops a change too opens no third stream, and the send stays `awaiting`.
- A replay folds whole to its `Bookmark`, then a later change is dropped: the stream opens again.
- A reconnect's snapshot without the answer settles the send at its `Bookmark`, and not before.
- A second `Bookmark` leaves the reducer's items and `snapshotComplete` as they were.

`awaitedBeforeWatch` is gone from the source.

## When it lands

- [`apps/desktop/src/components/chat/CLAUDE.md`](../../apps/desktop/src/components/chat/CLAUDE.md), *Writes*: the line on how a send settles states the rule.
- [`apps/desktop/sidecar/internal/agent/CLAUDE.md`](../../apps/desktop/sidecar/internal/agent/CLAUDE.md): *Files and tables* gains the revision, and *Concurrency and lifecycle*'s line on the two watches says when the messages watch sends a `Bookmark`.
- [`apps/desktop/docs/read-contracts/README.md`](../../apps/desktop/docs/read-contracts/README.md): the subscriptions table and *Collection watch* state the allowance. [`webview.md`](../../apps/desktop/docs/read-contracts/webview.md) says the reducer keeps a `Bookmark`'s revision and loses it with a dropped change.
- [`apps/desktop/docs/persisted-data.md`](../../apps/desktop/docs/persisted-data.md): the `app.db` row names `chats.revision` and `messages.commit_revision`.
- A new ADR in `apps/desktop/docs/adr/`: a chat's revision orders a read against a commit, and rides the `Bookmark`. It records the rejected re-read and the per-frame revision.
- [The chat outbox's ADR](../../apps/desktop/docs/adr/2026-10-17-the-chat-outbox-holds-each-chats-send-above-the-routes.md) is checked against the rule, and superseded if it states the old one.
