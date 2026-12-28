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

// The context panel's Running dock: a card per piece of the chat's running work, each
// saying what it does, setting its run's sandbox and mode in place, and stopping it. It is
// drawn for every chat, at the height the user drags it to, and its cards scroll inside it,
// so a card coming or going moves nothing above it.
import { Button } from '@kubetail/ui/elements/button';
import { Bot, Clock, LoaderCircle, ScrollText, SquareTerminal } from 'lucide-react';
import { useCallback, useId, useMemo, useRef, useState } from 'react';

import { ModePopover, OutsideModePopover } from '@/components/chat/mode-popover';
import { SandboxPopover } from '@/components/chat/sandbox-popover';
import { ResizeHandle } from '@/components/primitives/resize-handle';
import { VisibleText } from '@/components/primitives/visible-text';
import {
  runningWorkOf,
  useBackgroundTaskStop,
  useChatRunCancel,
  useChatRunSettings,
  useChatRuns,
} from '@/lib/chat-runs';
import type { ChatRun, RunSettings, RunningWork } from '@/lib/chat-runs';
import { focusApproval, useChatMessages, waitingInChat } from '@/lib/chats';
import { CARD_CHIP_CLASS } from '@/lib/control-style';
import { useDialog } from '@/lib/dialog';
import { hasSnapshot, snapshotState } from '@/lib/graphql/use-folded-subscription';
import { usePersistedSize } from '@/lib/persisted-size';
import { useSandbox } from '@/lib/sandbox';
import type { SandboxState } from '@/lib/sandbox';
import { runScope } from '@/lib/when-settings-apply';
import type { SettingsScope } from '@/lib/when-settings-apply';

function StopRun({ runID }: { runID: string }) {
  const { stopping, stop } = useChatRunCancel(runID);
  return <StopButton stopping={stopping} onClick={stop} />;
}

function StopTask({ toolCallID }: { toolCallID: string }) {
  const { stopping, stop } = useBackgroundTaskStop(toolCallID);
  return <StopButton stopping={stopping} onClick={stop} />;
}

function StopButton({ stopping, onClick }: { stopping: boolean; onClick: () => void }) {
  return (
    <Button type="button" size="xs" variant="outline" className="shrink-0" disabled={stopping} onClick={onClick}>
      Stop
    </Button>
  );
}

type RunControlsProps = { run: ChatRun; settings: RunSettings; scope: SettingsScope; sandboxState: SandboxState };

// The run's sandbox and mode, each set on the run alone. A set disables its control on
// every card of the run, which shows the run as the watch has it until the watch shows
// the change; a sandbox set holds the mode too, since the side decides which mode applies.
function RunControls({ run, settings, scope, sandboxState }: RunControlsProps) {
  const { openDialog } = useDialog();
  const sandbox = settings.sandboxOf(run);
  const mode = settings.modeOf(run);
  const outside = !run.sandbox.enabled;
  const error = sandbox.error ?? mode.error;
  return (
    <>
      <div className="flex flex-wrap items-center gap-1">
        {(sandboxState.available === true || outside) && (
          <SandboxPopover
            sandbox={run.sandbox}
            sandboxState={sandboxState}
            locked={sandbox.setting}
            pending={sandbox.setting}
            onSwitch={sandbox.set}
            onOpenSettings={() => openDialog('settings', 'Sandbox')}
            scope={scope}
          />
        )}
        {outside && (
          <OutsideModePopover
            disabled={sandbox.setting}
            onOpenSettings={() => openDialog('settings', 'Permissions')}
            scope={scope}
          />
        )}
        {sandboxState.available === true && !outside && (
          <ModePopover
            mode={run.permissionMode}
            disabled={sandbox.setting || mode.setting}
            onPick={mode.set}
            onOpenSettings={() => openDialog('settings', 'Permissions')}
            scope={scope}
          />
        )}
      </div>
      {error !== null && (
        <p className="text-xs text-destructive">
          <VisibleText text={error} />
        </p>
      )}
    </>
  );
}

// Each kind's icon and own words: its title and second line where the work has none, and
// who waits in the status line, which never says a card's title, the model's text.
const KINDS = {
  turn: { icon: LoaderCircle, title: 'This turn', line: null, waiter: 'This turn' },
  agent: { icon: Bot, title: 'Agent', line: 'Background agent', waiter: 'A background agent' },
  // A command's line is where it runs, which its card always has.
  command: { icon: SquareTerminal, title: 'Background command', line: null, waiter: 'A background command' },
  watch: { icon: ScrollText, title: 'Log watch', line: 'Log watch', waiter: 'A log watch' },
} as const satisfies Record<RunningWork['kind'], unknown>;

/**
 * Whose settings a card's controls set, as the card names it. A command's are its run's,
 * which the run's own card and its other commands' cards set too.
 */
function scopeOf(work: RunningWork, run: ChatRun): SettingsScope {
  const byTurn = run.parentToolCallID == null;
  if (work.kind === 'command') return runScope(byTurn ? 'its turn' : 'its agent');
  return runScope(byTurn ? 'this turn' : 'this agent');
}

// `docked` is the approval id of the request the transcript draws, if any.
type WorkCardProps = { work: RunningWork; settings: RunSettings; sandboxState: SandboxState; docked?: string };

function WorkCard({ work, settings, sandboxState, docked }: WorkCardProps) {
  const kind = KINDS[work.kind];
  const line = work.line ?? kind.line;
  const request = work.waitingRequest;
  // The transcript draws one request at a time: another's is not drawn yet.
  const queued = request !== null && request.approval.id !== docked;
  return (
    <li className="flex min-w-0 flex-col gap-1.5 rounded-lg border bg-card p-2.5">
      <div className="flex min-w-0 items-center gap-2">
        {/* The turn's spinner is no live region, unlike the library's: a card's arrival is not announced. */}
        <kind.icon
          aria-hidden
          className={`size-4 shrink-0 text-muted-foreground ${work.kind === 'turn' ? 'animate-spin motion-reduce:animate-none' : ''}`}
        />
        <span className="min-w-0 flex-1 truncate text-sm font-medium">
          <VisibleText text={work.title ?? kind.title} />
        </span>
        {work.kind === 'turn' || work.kind === 'agent' ? (
          <StopRun runID={work.run.id} />
        ) : (
          <StopTask toolCallID={work.toolCallID} />
        )}
      </div>
      {line !== null && (
        // A command's line is where it runs, which a cut would hide: it wraps. Every other
        // line is the model's text or a short word of the app's.
        <p className={`text-xs text-muted-foreground ${work.kind === 'command' ? '' : 'truncate'}`}>
          <VisibleText text={line} />
        </p>
      )}
      {work.kind === 'command' && work.run && (
        <p className="text-xs text-muted-foreground">
          {work.run.parentToolCallID == null
            ? 'Settings of the turn that started it'
            : 'Settings of the agent that started it'}
        </p>
      )}
      {work.kind !== 'watch' && work.run && (
        <RunControls run={work.run} settings={settings} scope={scopeOf(work, work.run)} sandboxState={sandboxState} />
      )}
      {work.waiting && (
        <div>
          {/* Takes focus to the docked request; it never answers one. */}
          <Button
            type="button"
            size="xs"
            variant="ghost"
            className={CARD_CHIP_CLASS}
            disabled={request === null || queued}
            onClick={() => request && focusApproval(request.approval.id)}
          >
            <Clock aria-hidden className="size-3" />
            {queued ? 'Waiting on you · queued' : 'Waiting on you'}
          </Button>
        </div>
      )}
    </li>
  );
}

/**
 * What the two status lines say of the cards newly waiting: once each time a card starts
 * to wait. Each new wait is said in the line that was empty, and the other is emptied, so
 * the same words said twice in a row are still new text a reader announces.
 */
function useWaitingAnnouncements(work: RunningWork[]): [string, string] {
  const waiting = work.filter((w) => w.waiting);
  const keys = waiting.map((w) => w.key).join('\n');
  const [seen, setSeen] = useState({ keys: '', lines: ['', ''] as [string, string], next: 0 });
  if (seen.keys !== keys) {
    const before = new Set(seen.keys.split('\n'));
    const fresh = waiting.filter((w) => !before.has(w.key));
    const said = fresh.map((w) => `${KINDS[w.kind].waiter} is waiting on you.`).join(' ');
    // A wait ended and none began: a line left as it was could name a card that no longer waits.
    if (said === '') setSeen({ ...seen, keys, lines: ['', ''] });
    else setSeen({ keys, lines: seen.next === 0 ? [said, ''] : ['', said], next: 1 - seen.next });
  }
  return seen.lines;
}

// The dock's height. It shrinks toward `min` before the panel above it gives up its last
// `PANEL_MIN_PX`, so a short window keeps both in reach.
const DOCK_HEIGHT = { min: 80, max: Infinity, initial: 200 };
const PANEL_MIN_PX = 96;

function Heading({ id, count }: { id: string; count: number }) {
  return (
    <div className="mb-2 flex h-6 shrink-0 items-center justify-between text-[13px] font-medium text-muted-foreground">
      <h2 id={id}>Running</h2>
      {count > 0 && <span>{count}</span>}
    </div>
  );
}

function ChatWork({ chatID, headingId }: { chatID: string; headingId: string }) {
  const { runs, phase: runsPhase } = useChatRuns(chatID);
  const { messages, phase: messagesPhase } = useChatMessages(chatID);
  const work = useMemo(() => runningWorkOf(runs, messages), [runs, messages]);
  const docked = useMemo(() => waitingInChat(messages)[0]?.approval.id, [messages]);
  const settings = useChatRunSettings(runs);
  const sandboxState = useSandbox();
  const [first, second] = useWaitingAnnouncements(work);
  // Either read failing before its first snapshot hides cards: the runs' the turn and its
  // agents, the messages' the tasks. The cards the other read gives stay.
  const failed = snapshotState(runsPhase) === 'failed' || snapshotState(messagesPhase) === 'failed';
  // Until both reads answer, an empty list says nothing: it may be about to fill.
  const answered = hasSnapshot(runsPhase) && hasSnapshot(messagesPhase);
  return (
    <>
      <p role="status" className="sr-only">
        {first}
      </p>
      <p role="status" className="sr-only">
        {second}
      </p>
      <Heading id={headingId} count={work.length} />
      {failed && (
        <p className="mb-2 shrink-0 text-[13px] text-muted-foreground">The chat’s running work could not be read.</p>
      )}
      {work.length > 0 && (
        <ul className="-mx-1 flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-1">
          {work.map((w) => (
            <WorkCard key={w.key} work={w} settings={settings} sandboxState={sandboxState} docked={docked} />
          ))}
        </ul>
      )}
      {work.length === 0 && answered && <Nothing />}
    </>
  );
}

function Nothing() {
  return <p className="text-[13px] text-muted-foreground">Nothing running</p>;
}

/**
 * The Running section: `chatID` is the chat drawn, null for a new chat, which runs nothing
 * yet, and undefined for one the panel shows nothing of.
 */
export function RunningDock({ chatID }: { chatID: string | null | undefined }) {
  const [height, setHeight] = usePersistedSize('chat-running-height', DOCK_HEIGHT);
  const ref = useRef<HTMLElement>(null);
  const bounds = useCallback(
    () => ({ min: DOCK_HEIGHT.min, max: ref.current!.parentElement!.clientHeight - PANEL_MIN_PX }),
    [],
  );
  const headingId = useId();
  return (
    <section
      ref={ref}
      aria-labelledby={headingId}
      style={{ height }}
      className="relative flex min-h-20 flex-col border-t px-4 pt-3 pb-4"
    >
      <ResizeHandle edge="top" bounds={bounds} onResize={setHeight} label="Resize running work" />
      {/* Keyed, so another chat starts with none of this one's sets or announcements. */}
      {chatID ? <ChatWork key={chatID} chatID={chatID} headingId={headingId} /> : <Heading id={headingId} count={0} />}
      {chatID === null && <Nothing />}
    </section>
  );
}
