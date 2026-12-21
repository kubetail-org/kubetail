# Step 2: Let the composer set every setting

## Goal

The user can set each of the chat's settings from its composer: network can be turned on, and Auto is offered. Settings › Permissions says its modes are defaults for new chats. It builds on step 1, which makes the chat's settings decide its work and makes the composer draw them. The model it builds is in the [README](README.md).

## Design

### Network

**The user can turn network on and off from the composer**, in new and existing chats. Today the switch is drawn only once network is on, so nothing in the composer turns it on.

- In the sandbox, the composer always draws the network switch.
- **Turning it on asks first**: the existing dialog says commands can send what they read to any server, and only its confirm turns it on. Turning it off asks nothing.
- **Leaving the sandbox turns network off**, as `chatSandboxDisabledSet` does today. Coming back into the sandbox starts with network off.
- **Where network is unavailable, it cannot be turned on**, and the composer says why, as its unavailable line does today. A chat that already has network on, from before network became unavailable, still draws the switch on, and the user can turn it off, as `NetworkSwitch` allows today. Only turning it on is disabled, so a stored on never hides behind a switch drawn off.

In a new chat the switch writes the outbox entry, and the send that creates the chat stores it.

### The mode menu

**The composer offers Auto**, drawn as a mode like the others, in place of *Coming soon*. **Each mode's line says what it reaches, by surface.** No pick asks for a confirm.

| Surface | Auto's line |
| --- | --- |
| The composer | Allows routine changes without asking, including for work already running. |
| Settings | New chats allow routine changes without asking. |

The other modes' lines differ the same way: the composer's say a pick reaches running work, and Settings' say they set where new chats start. `MODES` in `src/lib/permission-modes.ts` is shared with Settings, so whether Auto is offered becomes a choice per surface:

| Surface | Auto offered |
| --- | --- |
| The composer | Yes |
| Settings › Every cluster | Yes |
| Settings › each cluster | Yes |
| Settings › cloud accounts | No, as today |

**Outside the sandbox, the chat keeps its mode.** The composer shows the fixed Manual button (`OutsideModePopover`), whose popup says every command asks first there. The chat's mode does not change. Back in the sandbox, the mode button shows it again: a user who picks Auto, leaves the sandbox and comes back finds Auto still picked.

### What Send waits on

| State | Send waits for the cluster's permission settings |
| --- | --- |
| An existing chat | No: its own mode decides |
| A new chat with a mode picked | No |
| A new chat with no mode picked | Yes: the cluster's mode is the mode it starts with |

**Send still waits while a set the user made is unanswered** (`switching`), as today. #2622, still open for #2617, adds a hold and a Send gate around the stricter-of calculation that step 1 removes: #2622 closes, and this step closes #2617.

### Settings › Permissions

Beside "Every cluster" and each cluster's mode, Settings says: "The mode new chats on this cluster start with." A change there reaches no existing chat.

## Tasks

1. **Planned.** The network switch, always drawn in the sandbox.
2. **Planned.** Auto per surface; the outside-sandbox mode kept.
3. **Planned.** What Send waits on; Settings › Permissions wording.

## Acceptance cases

Each is a webview test named for its property.

- **Network can be turned on.** In a new chat and in an existing one, turning network on opens the dialog, and only its confirm turns it on. Turning it off asks nothing.
- **Leaving the sandbox turns network off**, and coming back starts with it off.
- **Unavailable network** cannot be turned on, and the composer says why.
- **A stored network-on can still be turned off.** A chat with network on, on a machine where network has since become unavailable, draws the switch on, and turning it off sets it off. Turning it on again stays disabled.
- **Each surface describes its own effect.** The composer's Auto line names work already running; Settings' names new chats.
- **Auto is offered where it should be.** The composer, Settings › Every cluster and Settings › each cluster offer Auto. Settings › cloud accounts does not.
- **The mode survives the sandbox.** Pick Auto, leave the sandbox, and come back: the button shows Auto.
- **A mode pick reaches the chat at once.** Pick Read-only while a turn runs: `chatPermissionModeSet` is called, and the button shows Read-only once it is answered.
- **Send's waits.** An existing chat, and a new chat with a mode picked, can send while the permission settings watch reconnects. A new chat with no mode picked waits for it. Any chat waits while a set it made is unanswered.
- **Settings say they are defaults.** Settings › Permissions draws the line beside each mode.

## When it lands

- **The guides**: `apps/desktop/src/components/chat/CLAUDE.md` (what Send waits on, the mode menu, the network switch) and `apps/desktop/src/components/settings/CLAUDE.md` (Auto offered per surface, the modes as defaults for new chats).
- **The network record** [network is the user's switch](../../../apps/desktop/docs/security/2026-10-04-network-is-the-users-switch.md), for the switch drawn in the sandbox.
- Delete this step's spec and its row in the README.
