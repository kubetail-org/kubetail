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

import { cn } from '@kubetail/ui/lib/utils';
import { CirclePause } from 'lucide-react';

import { ModelDescription } from '@/components/chat/model-description';
import { Elapsed } from '@/components/primitives/elapsed';
import { LiveMark } from '@/components/primitives/live-mark';
import type { ToolActionKind } from '@/gql/graphql';
import type { ChatToolCall } from '@/lib/chats';
import { SMALL_ICON_STROKE } from '@/lib/control-style';
import { descriptionLine } from '@/lib/visible-text';

// What a running call is doing, by its kind.
const RUNNING: Record<ToolActionKind, string> = {
  Command: 'Running a command',
  Read: 'Reading a file',
  Write: 'Writing a file',
  Edit: 'Editing a file',
  Search: 'Searching the web',
  Fetch: 'Fetching a page',
  Stop: 'Stopping a task',
  Memory: 'Updating memory',
  Delegate: 'Running an agent',
  KubeQuery: 'Querying the cluster',
  LogsView: 'Opening logs',
  LogsRead: 'Reading logs',
  LogsWatch: 'Watching logs',
};

// What the answer is doing now: its running call, else its text or its thinking.
function statusOf(running: ChatToolCall | undefined, writing: boolean): string {
  if (running) return running.actionKind ? RUNNING[running.actionKind] : 'Running a tool';
  return writing ? 'Writing' : 'Thinking';
}

// The one line at the foot of an answer in flight: what it is doing now and how long
// the turn has worked, or, while it waits on a request, that it is paused. The running
// call's description is the model's claim, drawn after its kind as a settled call's row
// draws it, on a line of its own when too little room is left to cut it short. A memory
// call for every cluster says so, running or first to wait, as its row does, and wraps
// to a line of its own before it is cut.
//
// The status element stays mounted across every state, so a screen reader announces
// each change of its text; the clock, which ticks every second, sits outside it.
export function LiveLine({
  call,
  writing,
  paused,
  since,
}: {
  /** The answer's own call that runs now or, while paused, the call of the first request below. */
  call: ChatToolCall | undefined;
  /** Whether the answer's text has begun. */
  writing: boolean;
  /** Whether the turn waits on the user's decision. */
  paused: boolean;
  since: number;
}) {
  const description = !paused && call?.action ? descriptionLine(call.action.description) : '';
  const everywhere = call?.action?.memory?.scope === 'everywhere';
  // Each piece ends in the space before the next, where a wrap hides it, and the
  // colon ends whichever of the kind and the scope is last.
  const colon = description === '' ? '' : ':\u00a0';
  return (
    <p className={cn('mt-2 flex min-w-0 items-center gap-2 py-1 text-sm/5', paused && 'text-primary')}>
      {paused ? <CirclePause aria-hidden className="size-4 shrink-0" strokeWidth={SMALL_ICON_STROKE} /> : <LiveMark />}
      <span
        role="status"
        className={cn('flex min-w-0 flex-wrap', !paused && 'animate-shimmer text-shimmer motion-reduce:animate-none')}
      >
        {paused ? (
          <span className="min-w-0">
            Paused until you decide on the request below{everywhere && ' (for\u00a0every\u00a0cluster)'}
          </span>
        ) : (
          <>
            <span className="shrink-0 whitespace-nowrap">
              {statusOf(call, writing)}
              {everywhere ? '\u00a0' : colon}
            </span>
            {everywhere && <span className="shrink-0 whitespace-nowrap">for every cluster{colon}</span>}
            {description !== '' && (
              <span className="flex min-w-12 flex-1">
                <ModelDescription line={description} quoted={false} />
              </span>
            )}
          </>
        )}
      </span>
      {!paused && (
        <span className="shrink-0 text-xs text-muted-foreground/70">
          <Elapsed since={since} />
        </span>
      )}
    </p>
  );
}
