# Step 4 — Tray menu

Prerequisite: steps 2a and 3 on `wip/desktop-bell`. [The sequence's README](README.md) holds the decisions.

Optional: the work can land without this step. The tray menu opens with the bell's summary, as numbers.

## Design

```
2 open incidents
1 agent waiting on you
──────────────────────────────────────
New Window
Show Main Window
──────────────────────────────────────
Quit
```

**The bell state carries each section's count.** The state watch keeps its contract and its names: its value grows. `Section` gains `Count`, and the gRPC `BellState` gains `open_incidents` and `waiting_chats`, filled from the sources registered as `incidents` and `chats`. Each source counts what its section lists: the open counted incidents, and the chats that wait. The GraphQL type stays as it is: the bell counts its own lists.

**The lines are fixed words around a number**, a tested function of the state, with a singular and a plural form each. A line whose count is zero is left out, and with none the menu has no summary and no separator. No name from a cluster, a chat or a model is in the menu.

**The menu is rebuilt when a line it shows changes**, by the watch that draws the dot, through `rebuild_tray_menu`: a count anywhere, and on Linux the severity, which step 2a already rebuilds on. Step 2a's severity line stays first there.

**A line's press surfaces the main window on its section.** The press waits for the window's page as a notification's press does (`notification_press_take`).

| Line | The page |
| --- | --- |
| Incidents | opens the Incidents dialog on none, as a summary notification's press does |
| Waiting on you | opens the bell |

`Press` gains what names the bell. `IncidentsProvider` takes every press, as now, and the bell reads from it the one that names it.

## Tasks

| Task | Status | PR |
| --- | --- | --- |
| 1. Counts | Planned | — |
| 2. Lines | Planned | — |
| 3. Press | Planned | — |

1. **Counts.** `Section.Count` in each source, and the two counts on the gRPC value, by source name.
2. **Lines.** The lines' text, the rebuild on a changed count, and the menu's ids.
3. **Press.** The press that names the bell, and the bell opening on it.

## Acceptance

- Each line reads in the singular for one and the plural for more, and is left out at zero (`the_summary_lines_are_fixed_words_and_numbers`).
- A frame that changes a count rebuilds the menu; one that changes none does not, except on Linux when the severity changes (a warning becoming critical with both counts fixed rebuilds it).
- The Incidents line surfaces the main window with the Incidents dialog open on none.
- The Waiting on you line surfaces the main window with the bell open, which marks it seen.
- A press with no window open opens one, and the page takes the press once it listens.
- A window's page can take only the press of the window it is in, as now (MON-14).

## When it lands

- `apps/desktop/src-tauri/CLAUDE.md`'s `tray/` line says the menu opens with the summary and what a line's press does.
- `apps/desktop/src/components/monitoring/CLAUDE.md` says a press can name the bell.
- `apps/desktop/docs/security-model/monitoring.md`: MON-14 says a press carries an incident's id or the bell, and a new row says the tray menu holds fixed words and numbers alone, pinned by the acceptance test above.
