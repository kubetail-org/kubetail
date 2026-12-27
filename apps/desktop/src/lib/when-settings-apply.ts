// Copyright 2024 The Kubetail Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// When a change to a sandbox or a permission mode applies, in the words every control
// that makes one shares: the composer's, for the chat's next run, and a running task's
// card's, for that run alone.

const APPLIES_FROM = 'from your next message, or sooner if background work finishes and the agent replies.';

const RUNNING_WORK_KEEPS = 'Work already running keeps the settings it started with.';

/** Whose settings a control changes: what its lines say of them and of when a change applies, and how its button is drawn. */
export type SettingsScope = {
  /** Whose commands the control sets, in its labels: "this chat", "this turn". */
  owner: string;
  /** Says a capability turned on stays the owner's while its sandbox is off. */
  remembers: string;
  /** Ends a switch's line in a popover; null where the popover's last line says it. */
  rowApplies: string | null;
  /** Ends a confirm dialog's description. */
  confirmApplies: string;
  /** The popover's last line. */
  closing: string;
  /** What changing the side the commands run on ends, said before the change; null where it ends nothing. */
  sideChange: string | null;
  /** Whether the control's button is a card's chip, with a chevron, in place of the composer's. */
  chip: boolean;
};

/** The composer's: what the chat's next run starts with. */
export const NEXT_RUN: SettingsScope = {
  owner: 'this chat',
  remembers: 'This chat remembers this setting.',
  rowApplies: `Applies ${APPLIES_FROM}`,
  confirmApplies: `This applies ${APPLIES_FROM} ${RUNNING_WORK_KEEPS}`,
  closing: RUNNING_WORK_KEEPS,
  sideChange: null,
  chip: false,
};

/**
 * A running task's card's: one run, the turn or an agent, from its next action. `owner`
 * names it as the card does: "this turn", or "its agent" on a command's card. Every card
 * of the run sets the same settings, and a command already running keeps its sandbox.
 */
export function runScope(owner: string): SettingsScope {
  const applies = sentences(
    `Applies to ${owner}'s next actions, and to the commands and agents it starts after.`,
    'Commands already running keep the sandbox they started in.',
    'The chat and its other work keep their settings.',
  );
  return {
    owner,
    remembers: `${owner.charAt(0).toUpperCase()}${owner.slice(1)} keeps this setting.`,
    rowApplies: null,
    confirmApplies: applies,
    closing: applies,
    sideChange: `Moving ${owner} into or out of the sandbox withdraws its commands that are waiting for your answer.`,
    chip: true,
  };
}

/** The lines a scope has, as one text. */
export const sentences = (...lines: (string | null)[]) => lines.filter((line) => line !== null).join(' ');
