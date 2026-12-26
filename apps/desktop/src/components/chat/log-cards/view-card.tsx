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
// A LogsView call in the transcript. Chat mode's newest live view is the log viewer
// (`live.tsx`). Every other is a block over a fixed window of its lines (`inline.tsx`). While a
// log window shows the call, the card is one row that names it and can move it back. The
// dashboard's chat opens no log windows, so its cards have no button. The button and the lines
// wait for the chat's cluster.
import { ScrollText } from 'lucide-react';
import { useState } from 'react';
import { useClient } from 'urql';

import { ModelDescription } from '@/components/chat/model-description';
import { AnchorLine } from '@/components/logs/anchor-line';
import { FilterNote } from '@/components/logs/filter-note';
import { SourcesLine } from '@/components/logs/log-source-line';
import type { FilterSummary } from '@/components/logs/log-viewer';
import { VisibleText } from '@/components/primitives/visible-text';
import type { AppMode } from '@/lib/app-mode';
import type { ChatToolCall } from '@/lib/chats';
import { INLINE_LOADING, useInlineLogLines } from '@/lib/inline-log-lines';
import { createLogsClient } from '@/lib/logs-client';
import { runsLive } from '@/lib/logs-view';
import type { LogsViewAction } from '@/lib/logs-view';
import { useCardResize } from '@/lib/transcript-scroll';
import { descriptionLine } from '@/lib/visible-text';

import { LogsViewButtons, MovedViewButtons, useViewPlace } from './buttons';
import { LogsViewInline } from './inline';
import { LogsViewLive, LogsViewReserved } from './live';

// The window over the chat's cluster, its client built once per mount.
function InlineWindow({
  clusterID,
  action,
  until,
}: {
  clusterID: string;
  action: LogsViewAction;
  until: string | null;
}) {
  const urql = useClient();
  const [client] = useState(() => createLogsClient(urql, clusterID, action));
  const state = useInlineLogLines(client, action, until);
  return <LogsViewInline action={action} state={state} />;
}

export function LogsViewCard({
  call,
  action,
  chatID,
  clusterID,
  mode,
  until,
}: {
  call: ChatToolCall;
  action: LogsViewAction;
  chatID: string;
  /** The chat's cluster. Undefined until the list watch delivers the chat. */
  clusterID: string | undefined;
  mode: AppMode;
  /** The next view's `resolvedAt`, where this one stopped being live. Null while this is the chat's newest view, which alone may run live. */
  until: string | null;
}) {
  const place = useViewPlace(chatID, call.id, mode);
  const [filtered, setFiltered] = useState<FilterSummary | null>(null);
  const live = place === 'card' && mode === 'chat' && runsLive(action, until);
  const card = useCardResize(live ? 'live' : place);

  if (live) {
    return (
      <div ref={card} className="mt-1">
        {clusterID === undefined ? (
          <LogsViewReserved />
        ) : (
          <LogsViewLive
            chatID={chatID}
            callID={call.id}
            clusterID={clusterID}
            action={action}
            onFilterSummary={setFiltered}
          />
        )}
        <div className="mt-1.5 flex items-center gap-1.5 px-1">
          <ScrollText aria-hidden className="size-3.5 shrink-0" />
          <p className="min-w-0 truncate">
            <SourcesLine sources={action.sources} />
            {filtered && (
              <>
                {' · '}
                <FilterNote summary={filtered} />
              </>
            )}
          </p>
        </div>
      </div>
    );
  }

  if (place === 'window') {
    return (
      <div
        ref={card}
        data-testid="logs-moved"
        className="mt-1 flex items-center gap-2 rounded-md border bg-app-bar py-1 pr-1 pl-3"
      >
        <ScrollText aria-hidden className="size-4 shrink-0" />
        <p className="min-w-0 flex-1 truncate font-medium text-foreground">
          <SourcesLine sources={action.sources} />
        </p>
        <MovedViewButtons chatID={chatID} callID={call.id} />
      </div>
    );
  }

  const line = descriptionLine(call.action?.description ?? '');
  return (
    <div ref={card} className="mt-1 rounded-md border px-3 py-2">
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <p className="font-semibold text-foreground">
            Logs: <SourcesLine sources={action.sources} />
          </p>
          <p>
            <AnchorLine anchor={action.anchor} />
            {action.pinToEnd && ', pinned to the end'}
            {action.grep !== '' && (
              <>
                {', matching '}
                <span className="font-mono">
                  /<VisibleText text={action.grep} />/
                </span>
              </>
            )}
          </p>
          {line !== '' && <ModelDescription line={line} />}
          {call.output !== '' && (
            <p className="wrap-break-word opacity-70">
              <VisibleText text={call.output} />
            </p>
          )}
        </div>
        {mode === 'chat' && (
          <LogsViewButtons label="Expand" place={place} chatID={chatID} callID={call.id} clusterID={clusterID} />
        )}
      </div>
      {clusterID === undefined ? (
        <LogsViewInline action={action} state={INLINE_LOADING} />
      ) : (
        <InlineWindow clusterID={clusterID} action={action} until={until} />
      )}
    </div>
  );
}
