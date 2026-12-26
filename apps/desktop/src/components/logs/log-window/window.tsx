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

// A log window's page: its bar and footer around the view the host paired it with. The
// viewer's toolbar goes in the bar, and its feed in the footer. The page asks the host what
// it shows (`log_window_view`): a chat's call, whose view it reads from the chat's messages,
// or an object, whose logs it tails. The rest comes from the watches, and the grep and
// filters the user applied from the URL, so a reload draws the same view.
import { Button } from '@kubetail/ui/elements/button';
import { invoke } from '@tauri-apps/api/core';
import { useEffect, useState } from 'react';
import type { ReactNode } from 'react';

import { LogViewer } from '@/components/logs/log-viewer';
import type { FilterSummary, LogFeed } from '@/components/logs/log-viewer';
import { Loading } from '@/components/primitives/loading';
import { chatTitleOf, useChatMessages, useChats } from '@/lib/chats';
import { displayName, useClusters } from '@/lib/clusters';
import { reportHostError } from '@/lib/error-bus';
import type { ViewFilter } from '@/lib/log-source-filter';
import { createLogViewportHandle } from '@/lib/log-viewport';
import type { LogViewportHandle } from '@/lib/log-viewport';
import { createViewportPublisher } from '@/lib/log-window-push';
import { callStatus, callWindowState, chatStatus, clusterStatus } from '@/lib/log-window-state';
import type { CallSource, LogWindowSource, ObjectSource } from '@/lib/log-windows';
import { objectLogsAction } from '@/lib/logs-view';
import type { LogsView } from '@/lib/logs-view';
import { type TimestampChoices, TimestampChoicesProvider, useSettleTimestampChoices } from '@/lib/timestamp-settings';

import { LogsWindowBar } from './bar';
import { LogsWindowFooter } from './footer';
import { MoveBackButton } from './move-back-button';

/**
 * What the page reads of `log_window_view`'s answer: the source, and `generation`, the page
 * load the host counts, which every push names.
 */
type Answer<S extends LogWindowSource = LogWindowSource> = S & { generation: number };

type AppliedProps = {
  /** The grep the user applied in this window, from its URL; undefined for none. */
  grep: string | undefined;
  /** Called with each grep the user applies, for the URL to keep. */
  onGrepApplied: (grep: string) => void;
  /** The filters the user applied in this window, from its URL; undefined for none. */
  filters: ViewFilter[] | undefined;
  /** Called with the user's filters each time they apply, for the URL to keep. */
  onFiltersApplied: (filters: ViewFilter[]) => void;
};

function Notice({ children }: { children: ReactNode }) {
  return (
    <div className="flex flex-1 flex-col items-center justify-center gap-2 text-sm text-muted-foreground">
      {children}
    </div>
  );
}

export function LogsWindow(applied: AppliedProps) {
  const [answer, setAnswer] = useState<Answer | null>(null);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);

  // The host only reads here, so a second mount's call answers the same.
  useEffect(() => {
    let cancelled = false;
    invoke<Answer>('log_window_view').then(
      (next) => {
        if (!cancelled) setAnswer(next);
      },
      (e: unknown) => {
        if (cancelled) return;
        reportHostError(e);
        setFailed(true);
      },
    );
    return () => {
      cancelled = true;
    };
  }, [attempt]);

  if (answer) {
    return answer.type === 'call' ? (
      <CallPaired answer={answer} {...applied} />
    ) : (
      <ObjectPaired answer={answer} {...applied} />
    );
  }
  return (
    <>
      <LogsWindowBar cluster={undefined} action={undefined} />
      {failed ? (
        <Notice>
          <p>This log window could not load.</p>
          <Button
            variant="outline"
            size="sm"
            onClick={() => {
              setFailed(false);
              setAttempt((n) => n + 1);
            }}
          >
            Try again
          </Button>
        </Notice>
      ) : (
        <Notice>
          <Loading />
        </Notice>
      )}
    </>
  );
}

function CallPaired({
  answer,
  grep,
  onGrepApplied,
  filters,
  onFiltersApplied,
}: AppliedProps & { answer: Answer<CallSource> }) {
  const { chats, phase: chatsPhase } = useChats();
  const { messages, phase: messagesPhase } = useChatMessages(answer.chatId);
  const { clusters, phase: clustersPhase } = useClusters();
  const state = callWindowState(
    chatStatus(chats, chatsPhase, answer.chatId),
    callStatus(messages, messagesPhase, answer.callId),
    clusterStatus(clusters, clustersPhase),
  );
  const view = state.kind === 'view' ? state.view : null;

  // The viewport and the timestamp choices made here outlive the viewer, which a notice
  // unmounts, so a viewer mounted again continues the revisions.
  const [viewport] = useState(createLogViewportHandle);
  const [timestampChoices, setTimestampChoices] = useState<TimestampChoices>({});
  useSettleTimestampChoices(timestampChoices, setTimestampChoices);
  const [toolbarSlot, setToolbarSlot] = useState<HTMLDivElement | null>(null);
  const [feed, setFeed] = useState<LogFeed | null>(null);
  const [summary, setSummary] = useState<FilterSummary | null>(null);
  const [publisher] = useState(() =>
    createViewportPublisher({
      generation: answer.generation,
      viewport,
      send: (push) => invoke('log_window_viewport', push),
      report: reportHostError,
    }),
  );
  useEffect(() => publisher.start(), [publisher]);
  // The user is leaving for the app window, where the push is read.
  useEffect(() => {
    window.addEventListener('blur', publisher.flush);
    return () => window.removeEventListener('blur', publisher.flush);
  }, [publisher]);

  let body: ReactNode;
  switch (state.kind) {
    case 'view':
      body = (
        <View
          view={state.view}
          viewKey={state.view.callId}
          grep={grep ?? state.view.action.grep}
          viewport={viewport}
          onGrepApplied={onGrepApplied}
          filters={filters}
          onFiltersApplied={onFiltersApplied}
          onFilterSummary={setSummary}
          timestampChoices={timestampChoices}
          onTimestampChoicesChange={setTimestampChoices}
          toolbarSlot={toolbarSlot}
          toolbarEnd={<MoveBackButton />}
          onFeed={setFeed}
          chatTitle={state.chatTitle}
          clusterName={state.cluster ? displayName(state.cluster) : ''}
        />
      );
      break;
    case 'loading':
      body = (
        <Notice>
          <Loading />
        </Notice>
      );
      break;
    case 'failed':
      body = <Notice>This log view could not be read.</Notice>;
      break;
    case 'deleted':
      body = <Notice>This chat was deleted.</Notice>;
      break;
    case 'unavailable':
      body = <Notice>This log view is not available.</Notice>;
      break;
  }
  const { chatLink } = state;
  return (
    <>
      <TimestampChoicesProvider choices={timestampChoices}>
        <LogsWindowBar
          cluster={state.cluster}
          action={view?.action}
          filtered={view ? summary : null}
          toolbarSlotRef={setToolbarSlot}
        />
      </TimestampChoicesProvider>
      {body}
      <LogsWindowFooter
        feed={view ? feed : null}
        chatTitle={chatLink === undefined || chatLink === null ? chatLink : chatTitleOf(chatLink)}
      />
    </>
  );
}

// An object's logs (`objectLogsAction`). No chat reads this window, so it pushes no
// viewport.
function ObjectPaired({
  answer,
  grep,
  onGrepApplied,
  filters,
  onFiltersApplied,
}: AppliedProps & { answer: Answer<ObjectSource> }) {
  const { clusters } = useClusters();
  const cluster = clusters?.find((c) => c.id === answer.clusterId);
  const [viewport] = useState(createLogViewportHandle);
  const [timestampChoices, setTimestampChoices] = useState<TimestampChoices>({});
  useSettleTimestampChoices(timestampChoices, setTimestampChoices);
  const [toolbarSlot, setToolbarSlot] = useState<HTMLDivElement | null>(null);
  const [feed, setFeed] = useState<LogFeed | null>(null);
  const [summary, setSummary] = useState<FilterSummary | null>(null);
  const action = objectLogsAction(answer);

  return (
    <>
      <TimestampChoicesProvider choices={timestampChoices}>
        <LogsWindowBar
          cluster={cluster}
          action={action}
          name={answer.name}
          filtered={action ? summary : null}
          toolbarSlotRef={setToolbarSlot}
        />
      </TimestampChoicesProvider>
      {action ? (
        <View
          view={{ clusterId: answer.clusterId, action }}
          viewKey={answer.uid}
          grep={grep ?? ''}
          viewport={viewport}
          onGrepApplied={onGrepApplied}
          filters={filters}
          onFiltersApplied={onFiltersApplied}
          onFilterSummary={setSummary}
          timestampChoices={timestampChoices}
          onTimestampChoicesChange={setTimestampChoices}
          toolbarSlot={toolbarSlot}
          onFeed={setFeed}
          clusterName={cluster ? displayName(cluster) : ''}
        />
      ) : (
        <Notice>This log view is not available.</Notice>
      )}
      <LogsWindowFooter feed={action ? feed : null} />
    </>
  );
}

function View({
  view,
  viewKey,
  grep,
  viewport,
  onGrepApplied,
  filters,
  onFiltersApplied,
  onFilterSummary,
  timestampChoices,
  onTimestampChoicesChange,
  toolbarSlot,
  toolbarEnd,
  onFeed,
  chatTitle,
  clusterName,
}: {
  view: Pick<LogsView, 'clusterId' | 'action'>;
  /** What the viewer is keyed on: a new one lands at its anchor. */
  viewKey: string;
  /** The grep in effect: the user's, else the action's. */
  grep: string;
  viewport: LogViewportHandle;
  onGrepApplied: (grep: string) => void;
  /** The filters the user applied, over the action's own. */
  filters: ViewFilter[] | undefined;
  onFiltersApplied: (filters: ViewFilter[]) => void;
  onFilterSummary: (summary: FilterSummary | null) => void;
  timestampChoices: TimestampChoices;
  onTimestampChoicesChange: (choices: TimestampChoices) => void;
  toolbarSlot: HTMLElement | null;
  toolbarEnd?: ReactNode;
  onFeed: (feed: LogFeed) => void;
  /** The chat's title, empty for none; undefined in an object's window, which has no chat. */
  chatTitle?: string;
  clusterName: string;
}) {
  // The host builds the native title from these parts; an empty one keeps its place.
  const [first] = view.action.sources;
  const source = `${first.kind} ${first.name} in ${first.namespace}`;
  useEffect(() => {
    const parts = chatTitle === undefined ? [source, clusterName] : [source, chatTitle, clusterName];
    invoke('log_window_title', { parts }).catch(reportHostError);
  }, [source, chatTitle, clusterName]);
  // A notice that replaces the view names nothing, so the window takes the generic title.
  useEffect(
    () => () => {
      invoke('log_window_title', { parts: [] }).catch(reportHostError);
    },
    [],
  );

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <LogViewer
        key={viewKey}
        clusterId={view.clusterId}
        query={{ ...view.action, grep }}
        openAt={view.action.anchor}
        pinToEnd={view.action.pinToEnd}
        viewport={viewport}
        onGrepApplied={onGrepApplied}
        filters={filters}
        onFiltersApplied={onFiltersApplied}
        onFilterSummary={onFilterSummary}
        timestampChoices={timestampChoices}
        onTimestampChoicesChange={onTimestampChoicesChange}
        toolbarSlot={toolbarSlot}
        toolbarEnd={toolbarEnd}
        onFeed={onFeed}
      />
    </div>
  );
}
