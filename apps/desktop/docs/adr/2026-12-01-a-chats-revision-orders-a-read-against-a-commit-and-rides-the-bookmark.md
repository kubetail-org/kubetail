---
title: A chat's revision orders a read against a commit, and rides the Bookmark
date: 2026-12-01
scope: cross-cutting
status: Accepted
---

# A chat's revision orders a read against a commit, and rides the Bookmark

## Context

An accepted send stays `awaiting` until the window sees its answer, and Send, Reload and Edit
wait on it. Another window can rewind past that answer (`chatResend`) before this window sees it.
The webview then had two ways to settle: the answer's id in the messages watch, or the snapshot
of a connection opened after the send lacking it. On one connection, neither happens when the
mutation's response arrives after the rewind's frames, when the answer's `Added` and `Deleted`
fold into one batch, or when the answer is committed and rewound between two of the Local Server's
reads, so no frame names it. The send stayed `awaiting` until the pane was reopened (#1873).

## Decision

**Each chat has a revision** (`chats.revision`), which every transaction that inserts or deletes
the chat's message rows moves by one (`writeTurnRows`). A message records the revision it was
committed at (`messages.commit_revision`, `ChatMessage.commitRevision`), so `chatSend` and
`chatResend` return it with the answer.

**The revision rides the messages watch's `Bookmark`**: after a read's frames, `pumpMessages`
sends a `Bookmark` at the read's revision whenever it moved past the last one sent, even when the
diff is empty. A `Bookmark` means every frame of a read at its revision has been sent.

**An `awaiting` send is over when the watch holds its answer, or holds a whole read at or past
its `commitRevision`** (`settle(messages, revision)` in `chat-outbox.tsx`). `collectionWatchReducer`
keeps the last `Bookmark`'s revision. A fold that dropped a change (a null item) holds none, since
the item it lacks may be the answer, and `useChatMessages` opens its stream again, once, through
`useFoldedSubscription`'s `reopen`.

## Alternatives considered

**A re-read when the answer is missing.** A rewind is a `chatResend`, which starts a turn, so a
re-read gated on no turn in flight waits for the other window's answer, and one re-read can be
raced by the next rewind.

**A revision on every frame.** Frames are reduced in batches, and a batch can end partway through
a read: a send would settle before its answer's `Added` arrived.

**A revision moved by every write to a message**, a streamed chunk's included. The rule orders a
read against a commit, which an insert alone decides, and an answer in flight is served from
memory, so no count of writes stands for the transcript. A `Bookmark` per chunk would also double
the watch's frames.

## Consequences

The collection watch contract allows a later `Bookmark`, which adds no loading boundary; the
messages watch is the one publisher that sends one. A writer of message rows outside
`writeTurnRows` must move the revision in its own transaction, or a send it races can settle
before its answer is read. A transcript the Local Server cannot serve whole leaves a send `awaiting`
after one reopen, rather than reopening in a loop.
