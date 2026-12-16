# Security record — The dashboard view rides the question, 16 December 2026

**Subject:** a dashboard send carries what the user's dashboard shows, and the Local Server writes
it into the question's context block, under a `dashboard` key of the `## View` section: the page,
its namespace scope, status tab and text filter, and the object open in its detail. It extends
[the view rides the question](2026-10-17-the-view-rides-the-question.md). The living model is
[security-model.md](../security-model.md).

## What widens

**An object's status, and an event's text, reach the provider on a dashboard send.** Until now a
dashboard chat sent the cluster card alone, and the model read an object only through its own
`KubeQuery` or `kubectl`. Now the open object's kind, namespace, name, status label and verdict
ride the send, and for an event its type, reason, count, last seen, what it is about and its
message. A status label and an event message are text the cluster wrote. The send is the user's
act, and a dashboard context may ride the send that creates a chat, which a log view's snapshot
may not.

## What holds it

- **The Local Server reads the kind and the object, the webview names them.** The input is the
  page, the kind's `apiVersion` and `resource`, the namespace, the tab, the filter and the
  object's `uid`. Both are read on one snapshot of the chat's cluster's active cache, through
  `CachedData().ReadActive`, which reads nothing of a cache still connecting, answering as another
  cluster, or whose file failed, not even a kind that has listed. A KIND page's kind is found only
  once the catalog names it and its list has committed. Any other answer, a kind the catalog lacks
  included, refuses nothing, since a partial sweep or a clear can leave out a kind the cluster
  serves: the kind is left out, never taken from the webview's spelling, and the part is marked
  `cut`. The object is read by `uid` from the cache, and its row must be of the kind the input
  names; one the cache no longer holds is `"found": false` once its kind has listed. One it cannot
  say of, a row past the read's byte bound included, keeps its `uid` alone and the part is marked
  `cut`. The section's kind and the object's namespace, name and status are the cache's; the view's
  namespace scope, tab and filter are the send's
  (`TestTheDashboardSectionNamesOnlyWhatTheCacheHolds`, `TestASendLeavesOutAKindTheCacheDoesNotList`,
  `TestADashboardKindIsOneTheCacheLists`, `TestADashboardKindTheCacheCannotNameIsUnread`,
  `TestADashboardKindPastTheByteBoundIsUnread`,
  `TestADashboardReadOfAWithheldCacheReadsNothing`, `TestAnUnreadCacheLeavesTheKindAndObjectOut`,
  `TestADashboardObjectIsItsRow`, `TestTheDashboardSectionSaysAGoneObjectIsNotFound`,
  `TestADashboardObjectOfAKindNotYetListedIsUnread`, `TestADashboardObjectPastTheByteBoundIsUnread`).
  An event's own namespace is read from its body; no other body is read.
- **The card and the dashboard part describe one server.** The card is read at the server the
  dashboard reading was, and when the cluster has moved to another between the two, the reading
  is dropped: the part keeps the send's view and the object's `uid`, and is marked `cut`
  (`TestADashboardReadOfAnotherServerIsDropped`).
- **The reads are of the chat's stored cluster**, never the send's argument, outside the send's
  transaction, bounded by a timeout. A read past its timeout is left out and the part marked `cut`,
  so the question still goes (`TestASendWhoseCacheReadTimesOutGoesThrough`); a gone cluster reads
  nothing, and the send's own transaction refuses it as gone; any other failed read fails the
  send. The timeout bounds the wait behind a clear, but not opening and migrating a cache's file
  no one holds open, which can outlast it.
- **Dashboard mode alone, and bounds.** A dashboard context on a chat-mode chat or create is
  refused, as is one with neither part, a page whose kind fields do not match it, a tab off a KIND
  page, a namespace that is not a DNS-1123 label, a kind name past 253 bytes or spelling anything a
  group, version or resource name does not, a filter past 256 bytes, and a uid past 64 bytes or
  spelling anything but hex digits and `-`
  (`TestDashboardContextCheckRefusesWhatTheWebviewNeverBuilds`,
  `TestASendRefusesADashboardContextOutsideDashboardMode`).
- **No value spells the fence or the block's end.** Every value goes through `fencejson`, and a
  name, the selected namespace included, a status label, a verdict and an event's type, reason
  and message go through
  `logline.ForModel`, which strips control sequences and runs `safe.Redact`, before the cut
  (`TestTheDashboardSectionKeepsClusterTextInsideItsFence`,
  `TestTheDashboardSectionRedactsAnEventMessage`, `TestTheDashboardSectionRedactsAName`,
  `TestASendRedactsASecretShapedNamespace`). The prompt names the part data, not instructions.
- **Bounds on what is spelled.** The dashboard part is at most 2 KiB as it spells, a name 253 bytes,
  a status label 128, an event's message 512, the filter 256. Fields go in by importance while the
  part fits, and a part that left one out says `cut`
  (`TestTheDashboardSectionStaysUnderItsBudget`).
- **The part goes into that send's context block.** A question stores the block only when the
  whole rendered context, the card and the sandbox included, differs from the chat's newest block.
  So a send repeating the view with nothing else changed stores none, and one repeating it after
  the card changed stores a new block with it. A subagent's brief and a notice turn drop the whole
  View section, and a replay is answered by its key (`TestALaterSendCarriesTheDashboardViewOnlyInItsQuestion`,
  `TestTheSubagentsBriefCarriesNoDashboardView`, `TestANoticeTurnDropsTheDashboardView`,
  `TestAReplayIgnoresTheDashboardContext`).

## Residuals

- **The question stays in the transcript.** Every later send carries it, as it carries every
  earlier message, to whichever provider that send names.

- **Redaction is hygiene, never a boundary.** An event's message can carry a secret in a shape no
  rule knows. The boundary is the object the user opened.
- **A webview that could forge a dashboard context already holds the whole cluster surface.** The
  cache reads keep an honest client's names honest and keep text the webview spells out of the
  prompt, but a script in the webview can still name any kind and object the cache holds.
- **The filter is the user's own text**, fenced and cut, never read from the cache.
