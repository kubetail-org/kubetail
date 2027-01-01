---
title: A server move a read met ends its page or tail
date: 2026-12-31
scope: local-server
status: Accepted
---

# A server move a read met ends its page or tail

## Context

A page or a tail reads one server. If the cluster's connection reaches another server, or its
record names another, a read is refused with `cluster.ErrIdentityMismatch`. Call that a move. The
caller must hear of it: a monitor's run ends on it (`rt.ServerMoved()`), and a tail ends as
revoked, not with an ending that tells its caller to read again.

The read's own error did not reliably carry the move. Examples:

- A page's read meets the move, and the page's deadline passes in the same moment. The read
  answers the cancel.
- A read gets a 404, then asks the mirror whether the 404 speaks for its instance. That locate
  fails with the move, and the failure is read as "the status is stale". The page reads on.
- A tail gets a 401 on one pod and the move on another. It kept only the first fatal failure, so
  it ended as unauthorized.
- A quiet follow never locates again, so it stayed open on the new server.
- A tail's follow meets the move, and the tail's watch ends before its loop looks at the follow.
  The tail ended by the watch.
- A page waits on a tail's follow for its lines. The follow meets the move, and the page's wait
  runs out. The page named the stream as one it could not read, and answered.

Each was a separate place where another ending won, and each new exit of a read could add one.

A move does not go away: the next request over the connection meets it again. So a move no read
has met costs nothing to miss. The harm is a move a read did meet and then dropped: a page
answered, or a tail left open, on a cluster that is no longer the caller's.

## Decision

**Once a read of a page or a tail has met a move, the page or the tail ends by it, ahead of every
other ending: a cancel, the file's close, a spent write grace, another failure, or a page that
read on to an answer.** The move is noted where it is met and read where the page or the tail
ends. The read's error does not have to carry it.

- `kubelet.ServerMove` keeps the first `ErrIdentityMismatch` noted to it. Each `kubelet.Claim`
  has one (`Claim.Move`), and a page or a tail has one claim.
- A move is noted at its two sources. `Claim.Get` notes a connection that `ConnFor` refuses. A
  resolve pinned to the server notes the other: the syncer's locate for a caller's demand or probe
  (`syncer.locate`, through `logsync.Caller.Move`) and a tail's own resolve.
- A follow reads over a claim of its own, so its move is not on its callers' records. The follow
  reads its claim's record after each try and ends by it (`FollowState.EndedBy`), whatever the try
  answered: a wait that ran out, or a writer that failed, can end the try first. Its callers note
  the move from the follow's state: a demand that waits on the follow (`atFollow`), a tail as it
  ends (`endingAtClose`), and a tail that lets go of a follow its loop never took (`releaseNow`).
- A page reads the record as `Fetch` returns, and fails with it in place of any answer or error.
- A tail reads it in its live loop (`ServerMove.Done`) and in `tail.end`, which sends what the
  tail holds and ends as revoked. `endingAtClose` ranks it above the close's cause and
  `tail.fatal`. `TailFromCursor` reads it when the open fails.

Nothing looks for a move that no read has met. A read cancelled before its next request ends as a
cancel.

A write that outlives its demand by the write grace still fails as `errWriteGraceSpent`. The
locate before the write has noted the move by then, so the page or the tail ends by it.

Two endings rank above a move, because no caller reads the answer:

- **A tail's own cancel, and the service's close under a tail.** A cancelled tail sends no frame.
- **A follow that stops.** A follow reads over its own claim, for whoever holds it. It stops when
  its last holder has gone or its registry closes, and nobody reads a failure it meets then. A
  move it meets while it runs ends it (`FollowState.EndedBy`), and its tails and the pages that
  waited on it end by that. A quiet follow checks the mirror every `Timing.Steady`, and a move
  found there ends it too.

## Alternatives considered

- **Check for the move at each exit of a read**, before the cancel, as `pageQuery.readAll` did.
  Every exit needs its own check and its own race test, and the next exit written forgets it.
- **Record the move on the registry**, so every page and tail of a file reads it. A registry
  outlives a page, and not every mismatch lasts: a connection that has not yet said which server it
  reached answers one, and so does an identity that moves and moves back. A record shared by every
  later read would refuse them all.
- **Ask the connection again as a page or a tail ends.** This finds moves no read met. It costs a
  call on every failed page, under a context that may have ended. A caller that reads again finds
  those moves anyway.
- **Hold the rule only where a later read does not repair the loss.** Sorting the exits into those
  two kinds needs the same site-by-site reading that the record removes, and the line moves with
  each change to a read.

## Consequences

- A new exit of a read needs no check. It cannot drop a move, because the move is not its to carry.
- A new source of `ErrIdentityMismatch` in a page's or a tail's read must note it. Otherwise only
  the read's error carries it.
- A page that would have answered is now refused when one of its reads met a move and went on, as
  in the stale-status example above.
- A follow's move reaches its callers only through the follow's state, so each caller must look. A
  new way for a tail to let a follow go, or for a read to rely on one, notes `EndedBy`.
- A page that waited on a follow is refused when that follow met a move, though no read of the
  page's own did.
