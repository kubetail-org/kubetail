---
title: Raise an OS notification from the host, with text fixed per event type
date: 2026-12-02
scope: cross-cutting
status: Accepted
---

# Raise an OS notification from the host, with text fixed per event type

## Context

Monitoring runs while the app runs, and closing the last window leaves the app in the tray, so a
notification must reach the user with no window open. The Local Server decides what is queued for the
OS, and the host owns the OS integration. An OS notification draws text outside any window, and the
OS keeps it in its history. The names in it, such as a workload's or a cluster's, were written by a
cluster or by the user's kubeconfig. The inbox now keeps every notification, so the OS one is a
pointer to a row, not the only copy.

## Decision

**The Local Server decides and the host shows.** The host subscribes to
`NotificationService.SubscribeOSNotificationEventFeed` over the one host↔Local Server socket. It shows
each delivery after its stored cursor, `<state>/os-notifications.json`, or, with none, each created
since its launch. A group shows at most five, then a summary. macOS shows through
`UNUserNotificationCenter`; Windows and Linux through `tauri-plugin-notification`, which no window
may call.

**The text is fixed per `event_type` around the labels.** The title is `Kubetail`.
`incident_alerted` reads `<subject> on <target>: <signal>`. Each label is stripped of control and
format characters and cut to its bound, and on Linux it is escaped. An `event_type` the host lacks
shows `New notification` and no label. No `title`, `body` or model output reaches the OS.

**The host reads focus as it shows a group.** With a Kubetail window focused, it shows nothing and
moves the cursor on.

**A read notification is never shown, and is withdrawn where the platform can**: on macOS, and on
Linux for one this run showed. macOS removes a request still pending as well as one delivered, so
a read right after a show still takes it back. The host keeps which notifications each summary it
showed counts, and withdraws the summary once the feed has sent each of them read. Withdrawal rides the feed's read
updates alone, so it is ordered with the deliveries.

**A press carries the notification's id to the window it surfaced**, or none for one the host cannot
name, which opens the inbox. macOS names a press by the identifier it was shown under. Windows and
Linux name it by the `seq` it was shown under, from the newest 64 this run showed.

## Alternatives considered

- **Notifications from the webview.** There may be no window, and a page able to send them could
  draw any text in the OS's name.
- **The notification's `title` and `body` in the OS.** They are the producer's free text. A later
  producer could put model output there, and the host could not tell it from text of its own.
- **A per-launch counter as the plugin's id.** A tap on an earlier run's notification would name
  whichever notification this run gave the same number.
- **Clearing every OS notification once none is unread**, from the tray's unread watch or a frame
  on the feed. The tray's watch is a separate stream, so a stale zero could drop a later
  delivery's OS notification for good. On the feed, the Local Server cannot tell which banners the host
  shows: a newer unread delivery, or an older one the host was never sent, holds the clear back
  while every banner on screen is read.

## Consequences

An OS notification reaches the user from the tray, and no model can choose its wording. A label
within its bounds is shown as the cluster wrote it, so a workload can be named to read as another's.
Windows keeps a read notification in its Action Center, and reports a press only while the
notification is on screen. macOS serves only a signed app in its bundle, so its prompt, press and
withdrawal are checked by hand in a signed build.

The feed sends a read again only for the newest 100 deliveries. A notification read past them, or
deleted by the cap or the retention sweep before its read was sent, keeps its OS notification on
screen, and so does a summary counting it. A summary an earlier run made stays, since the host
keeps its members in memory alone. On Linux, the plugin shows a notification on a worker of its
own, so a withdrawal that comes within moments of the show may find nothing to close yet, and the
notification stays on screen.
A host that reconnects after more than 100 new deliveries starts from the newest 100, so the
older ones show no OS notification, though the inbox holds them.

## Revisit when

Users ask for an OS notification to say what a triage found. That needs output that is not free
text.
