---
title: Say how a subscription failed, and give its readers one phase
date: 2026-12-17
scope: cross-cutting
status: Accepted
---

# Say how a subscription failed, and give its readers one phase

## Context

A screen that reads a live list saw "no data yet" for three different things: the list still
loading, the Local Server having failed the subscription, and the transport being down. The
webview received the server's `subscriptionFailed` frame but handed none of it to the hooks
([ADR: watch-failure reporting](2026-08-14-watch-failure-reporting.md)).

Two more facts shaped the fix.

**A subscription can fail in two ways the client must treat differently.** A resolver that
returns an error, or an argument gqlgen cannot coerce, opens no stream: the Local Server
refused the subscription. A stream that opened can die later. A collection watch retries
either. A cursor tail retries a dead stream from its cursor, but a refused open would fail the
same way again, so its window stops following. gqlgen sends a refused open as a one-shot
response that skips `InterceptResponse`, so it carried no marker at all.

**Screens already read a `SubscriptionPhase`**: `connecting`, `reconnecting` or `live`. Most
tested `phase === 'connecting'` to draw a spinner.

## Decision

**The marker says how.** `extensions.subscriptionFailed` is `"open"` for a refused subscription
and `"stream"` for a stream that died (`local-server/graph/subscription_failure.go`). A
subscription's response that never passed `InterceptResponse` is gqlgen's one-shot answer to a
refused open, whatever refused it. A request gqlgen rejects before it dispatches, such as one
whose variables fail validation, reaches no operation interceptor: `InterceptResponse` marks its
error when the request came over SSE (`Server.ServeHTTP` notes that on the context).
`subscribe-exchange.ts` reads the value: an `open` failure goes to the operation context's
`onOpenFailed`, if set, and ends the stream; everything else takes the drop path.

**`useFoldedSubscription`'s `error` is urql's `CombinedError`.** The server's failure is its
`graphQLErrors`, with each error's `extensions.code`, held until the next healthy frame. A
transport that dropped or could not dial is its `networkError`, cleared by the reconnect's
`open`. A retry that cannot dial carries both. A graceful completion sets none.

**A screen reads one phase.** `subscriptionPhase(snapshotComplete, connected, error)` adds
`failed`: an error before the first delivery. An error over a held snapshot stays
`reconnecting`, since its rows are still last-known. `hasSnapshot(phase)` replaces the
`=== 'connecting'` tests, and `combinePhases` joins the phases of a read built from several
subscriptions. `useClusters()` and `useIncidents()` answer a `phase` beside their data.

## Alternatives considered

**Infer a refused open from the frame's place**: a marked frame before a connection's first
healthy frame. A tail of a quiet pod opens, sends nothing and then dies, and would be taken for
a refused open. The server knows which happened, so it says.

**Return `error` beside the data from each hook.** Hooks that already returned a `phase` would
not carry it, and a screen would join `connected`, `error` and its snapshot by hand.

**Hand a refused open to the caller through urql's sink.** `sink.error` delivers a result with
no data, but wraps the error as a `networkError`, and `errorReportExchange` would report it a
second time. The context callback keeps the errors whole.

## Consequences

- A screen can wait on `phase` and stop on `failed`, with no timer.
- A dead Local Server reads as `failed`, not as loading.
- Existing screens draw `failed` as they draw `connecting`. Each chooses its own failure state
  when it needs one.
- The marker's values are a contract between `subscription_failure.go` and
  `subscribe-exchange.ts`: a new value needs both.
- A stream that reconnects and stays silent keeps the server's `error` until its first frame.
