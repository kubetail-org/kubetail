---
title: List a chat's own grants in no composer
date: 2026-12-27
scope: frontend
status: Accepted
---

# List a chat's own grants in no composer

## Context

The composer drew an *N allowed* chip beside the sandbox switch, for an open chat holding any rule
or folder grant of its own. It opened a list of the chat's rules, which an approval answered
*Allow for this chat* wrote, and the folders granted for the chat, each with Remove.

Chat mode's context panel now lists the rules that decided the chat's actions, each with Revoke.
The chip repeated it beside the box the user types in, in every chat, and in the dashboard's chat.

## Decision

The composer lists none of the chat's own grants. A chat's rules are listed and revoked in chat
mode's context panel (`context-panel-permissions.tsx`). A chat's folder grants are listed nowhere
in the app and have no Remove: one ends when its chat is deleted, since `folder_grants.chat_id`
cascades. The question's context still tells the model which folders are open.

`useChatGrants` and the composer's `ChatPermissionRulesGet` query go with the chip.
`chatGrantsContext` stays: Settings' rule list, an approval that writes a rule and the panel's
Revoke carry it.

## Alternatives considered

- **List a chat's folder grants in the context panel, then remove the chip.** It keeps every grant
  in sight and revocable, at the cost of another section in the panel. The chip goes now; the panel
  can take the folders later.
- **Keep the chip in the dashboard's chat**, which has no context panel. The dashboard's chat would
  differ from chat mode's for no reason the user sees.

## Consequences

- A chat's folder grant opens its folder to that chat's commands until the chat is deleted, and the
  user cannot see it or revoke it in between. The path grants record said a grant is seen under the
  composer; that is no longer so.
- The dashboard's chat lists none of its rules. They are listed in chat mode's context panel when
  the same chat is opened there, and Settings lists always and cluster grants as before.
- Local-Server's `chatPermissionRulesGet` has no caller in the webview.

## Revisit when

A user needs to see or revoke a chat's folder grant without deleting the chat.
