# Desktop bell

Kubetail Desktop's bell becomes a summary of what needs the user's attention: agents waiting on an answer, and open incidents. A dot on the bell and on the tray icon says something is new since the bell was last opened, and its colour says how important.

Answers #1896. The work is built on `wip/desktop-bell` and lands on `main` in one PR.

| Step | Spec | Needs | Status | PR |
| --- | --- | --- | --- | --- |
| 1 | [Bell state](1-bell-state.md) | — | Planned | — |
| 2a | [Tray dot](2a-tray-dot.md) | 1 | Planned | — |
| 2b | [Bell popup](2b-bell-popup.md) | 1 | Planned | — |
| 3 | [Waiting on you](3-waiting-on-you.md) | 2b | Planned | — |
| 4 | [Tray menu](4-tray-menu.md) | 2a, 3 | Planned | — |

Steps 1 and 2 are a whole feature over incidents alone. Step 3 adds the chats that wait on the user. Step 4 is optional: the work can land without it.

## Decisions

- **The bell lists; the sidecar decides the dot.** Each section of the bell reads the watch its data already rides (`incidentCollectionWatch`, `chatCollectionWatch`). Nothing copies an item into a table of the bell's own. The dot's severity comes from one new read, the bell state watch, which the bell and the tray both draw.
- **The dot means new since the bell was last opened.** Opening the bell in any window marks it seen: the sidecar stores the position of the newest change, and the watch tells every window and the tray. The mutation that marks it returns the mark it replaced, which that popup holds as its *away mark*. Seen means opened, not drawn: a change made after the mark stays new until the next open, even if the open popup lists it.
- **An item is new by the position of the change that made it visible**, compared with the mark. Every source numbers its changes from one counter, `bell_seq`, in the transaction that makes each visible, never by a time: the monitor opens an occurrence `OpenAfter` past its first sighting and ends it `ResolveAfter` past its last.

  | Item | New while | Severity |
  | --- | --- | --- |
  | A counted incident that is open | it alerted, or its newest occurrence opened, past the mark | the incident's own |
  | A counted incident that ended `Resolved` | it ended past the mark | Info |
  | A counted incident whose triage finished `Done`, open or not | the triage finished past the mark | Info |
  | A chat that waits on an approval | it waits, whatever the mark is | Info |

- **The popup counts every new item and lists the newest**, so a dot never opens on *Nothing needs your attention.* Each list counts every item it qualifies, shows its newest three and, where a fuller view exists, links to it. The bell and the sidecar apply the same rules, each pinned by its own test.
- **The dot takes the highest severity among the new items**: Critical is red, Warning amber, Info blue. With none new there is no dot.
- **An incident is counted once it has alerted, until a triage the user asked for dismisses it.** `incidents.alerted_at` is the monitor's own record that an incident is worth the user's notice: a `baseline` incident has none, nor has one an automatic triage dismissed before it alerted. With the triage setting on, a new incident alerts only once its automatic triage ends, so it lights no dot until then, as it raises no notification. An alerted incident a manual triage dismissed stops counting, and stays out through later occurrences and their automatic triages, whatever the triage setting, until the user's next triage answers otherwise. An automatic triage never takes an alerted incident out or brings a dismissed one back: its answer is model output a cluster's text can steer (MON-20). An incident not counted lights no dot and is not in the bell; the Incidents dialog lists every incident, as it does now.
- **Nothing is dismissed.** An open incident leaves the bell when it ends, and a waiting chat when it is answered. What ended while the user was away is listed until the next time the bell opens.
- **Only a `Resolved` ending and a `Done` triage are news.** A `Stopped` or `Stale` occurrence ended because the user switched monitoring off or the target went unread, and nobody saw it recover. A `Failed` triage is listed in the Incidents dialog, not announced: a restart or a change to the triage setting fails many at once.
- **There is no number** on the bell or the tray icon. The counts are the sections' headings.
- **Colour is never the only signal.** The bell's accessible name and the tray's tooltip say the severity in fixed words: `new critical`, `new warning`, `new information`.
- **No text from a cluster or a model reaches the tray.** The tooltip and the menu lines are fixed words and numbers.
- **One package owns the state in the sidecar**, `internal/services/bell`, with the counter and the mark. It imports none of its sources: `agent/monitor` and `agent/chat` each implement its one small interface, as a later kind of item can from any layer above `services/`.

## Cut

- Muting a kind of incident, and acknowledging one.
- OS notifications for an approval or a server change.
- A count of open incidents on the bell or the tray icon. The dot leaves the room for one.
- An approval under *Since you were away*: one ends by the user's own answer or cancel.
- A cluster that comes to reach another server. Nothing in the app shows the change today, and nothing stores when it happened.

## Open questions

- **Where a waiting chat on another cluster opens.** Step 3 opens it in this window, switching the window's cluster as the picker does. The alternative is a new window on the chat's cluster.
- **The dot's corner on the tray icon** is #1701's remaining question. This work keeps the top-right corner.

## When it lands

The PR from `wip/desktop-bell` into `main`, beyond what each step lists:

- Deletes this folder and closes #1896.
- Comments on #1701 with what this work settled: a dot, not a number, coloured by severity, meaning new since the bell was last opened.
- Writes the desktop ADRs:
  - the bell summarizes what needs attention, and each section reads its source;
  - the dot means new since the bell was last opened, and the sidecar decides it, by one counter every source numbers its changes from;
  - an incident is counted once it has alerted, until a triage the user asked for dismisses it, which accepts that the model's answer can take it out.
- Adds one `apps/desktop/docs/TODO.md` entry per item under *Cut* worth keeping.
