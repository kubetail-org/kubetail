---
title: The bell and the tray show unread notifications
date: 2026-12-02
scope: cross-cutting
status: Accepted
---

# The bell and the tray show unread notifications

## Context

Monitoring raised alerts straight to the OS, and the bell and the tray counted open incidents. An
alert the user missed in the OS was gone. A dismissed one could not be found again, and nothing said
whether the user had seen it. Other producers will want to tell the user things too. The app needs
one place that keeps what it told the user, and one count of what the user has not yet seen.

## Decision

**A notification is a row of the inbox, kept in `app.db`.** The Local Server's
`services/notifications` owns it. A producer inserts it in the transaction that decides the event,
keyed by an `event_key` that makes a retry write nothing. It carries a severity, text for the inbox,
labels for the OS text, and a `destination` from a closed set. A destination names a place, never an
action. A notification is read once, and never unread.

**What the OS shows is an OS notification, and every name for it says so**: `os_notifications/`,
`os_notification_press_take`, `os_notification_deliveries`. Unqualified, *notification* means the
row, and the inbox is the list of them. A channel is a way a notification reaches the user: the
inbox, the OS, and later a toast or a sound. A delivery queues a notification for a channel that has
to remember it, as `OSNotificationDelivery` does for the OS, which then decides whether to show it.
A toast or a sound that answers the user's own action is feedback: it is never stored, and never a
notification.

**The bell and the tray count the unread notifications by severity.** The bell dots the loudest
and opens a popup of the list. `/notifications` is the full inbox. The tray dots the same
severity, with the same summary line. Neither marks anything read by being opened. A notification is
read when the user marks it, or when the place it leads to is drawn.

**The order in which the OS is told is its own table**, `os_notification_deliveries`. It holds a row
per notification queued for the OS, decided at insert from `notifications.os.enabled`, under an
`AUTOINCREMENT` `seq`. A `seq` follows commit order and is never given again. The host's cursor and
its plugin ids are `seq`s for that reason. A notification's own id is a UUIDv7, which sorts by
creation time, not by commit. A notification never queued has no `seq`, so the feed has no gaps but
the ones the retention cap leaves.

## Alternatives considered

- **Keep counting open incidents.** It counts what monitoring sees, not what the user has seen, and
  it has no room for another producer.
- **Order the OS feed by the notification's id or `created_at`.** Two transactions can commit out of
  the order their clocks read, so a cursor over either can skip a row that commits late.
- **A `seq` column on `notifications`.** It would be null for every row not queued for the OS. A
  setting changed later would leave some rows numbered and others not.
- **Mark read on opening the bell or the inbox.** Seeing a list is not seeing what is in it, and the
  count would fall to zero with nothing looked at.

## Consequences

What the user missed in the OS waits in the inbox, read or not, until retention deletes it. A new
producer adds an event type, its labels and their template in the host, and its destinations, and
nothing else. The host shows an OS notification only for a row the Local Server queued, so turning the OS
off stops new deliveries at once and leaves the inbox whole.

## Revisit when

A notification needs to sync across devices: a delivery's `seq` is this installation's alone.
