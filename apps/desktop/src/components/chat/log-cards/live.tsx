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

// The chat's newest live view on its card: the log viewer in a box of one height, so nothing
// the viewer draws moves the transcript, over a footer that says whether lines are coming in. The user enters it with a press or keyboard focus and
// leaves it with one elsewhere. Until then the wheel over it scrolls the chat. Each entry
// claims the composer's view for the card (`log-windows.tsx`), until the viewer unmounts.
import { cn } from '@kubetail/ui/lib/utils';
import { useEffect, useRef, useState } from 'react';
import type { FocusEvent, KeyboardEvent, PointerEvent } from 'react';

import { LogFeedStatus } from '@/components/logs/log-feed-status';
import { type FilterSummary, LogViewer, type LogFeed } from '@/components/logs/log-viewer';
import { createLogViewportHandle } from '@/lib/log-viewport';
import { useLogWindows } from '@/lib/log-windows';
import type { LogsViewAction } from '@/lib/logs-view';
import { type TimestampChoices, useSettleTimestampChoices } from '@/lib/timestamp-settings';

import { ExpandIconButton } from './buttons';

/** The height of the viewer's box, its toolbar, notices and footer included. */
export const LIVE_PX = 360;

// `isolate` keeps the viewer's overlays under the composer, which the transcript scrolls beneath.
const BOX_CLASS = 'isolate flex flex-col overflow-hidden rounded-md border bg-background text-foreground';

/** The box of a card that will get the viewer, before the chat's cluster is known. */
export function LogsViewReserved() {
  return <div data-testid="logs-live" aria-busy className={BOX_CLASS} style={{ height: LIVE_PX }} />;
}

// Whether the user is in the box, and the handlers that say so. React bubbles a portaled
// popover's events through the box, which `contains` would miss, so the box's handlers mark the
// event as inside before the document reads it. A press counts by itself: Safari-family webviews
// focus no button on a click. `onEnter` runs on every press, focus and key inside, and on a wheel
// once entered, so using the box counts even where the window gave its focus back.
function useEntered(onEnter: () => void) {
  const [entered, setEntered] = useState(false);
  const inside = useRef<Event | null>(null);
  // What had focus as the window lost it. The window focuses it again on its return, which is
  // not the user entering the box.
  const focusedAtBlur = useRef<Element | null>(null);

  useEffect(() => {
    const onEvent = (ev: Event) => {
      if (ev !== inside.current) setEntered(false);
      inside.current = null;
      focusedAtBlur.current = null;
    };
    const onBlur = () => {
      focusedAtBlur.current = document.activeElement;
    };
    document.addEventListener('pointerdown', onEvent);
    document.addEventListener('focusin', onEvent);
    window.addEventListener('blur', onBlur);
    return () => {
      document.removeEventListener('pointerdown', onEvent);
      document.removeEventListener('focusin', onEvent);
      window.removeEventListener('blur', onBlur);
    };
  }, []);

  const enter = () => {
    setEntered(true);
    onEnter();
  };
  const handlers = {
    onPointerDownCapture: (ev: PointerEvent) => {
      inside.current = ev.nativeEvent;
      enter();
    },
    onFocusCapture: (ev: FocusEvent) => {
      inside.current = ev.nativeEvent;
      if (ev.target !== focusedAtBlur.current) enter();
    },
    // Tab may be on its way out.
    onKeyDownCapture: (ev: KeyboardEvent) => {
      if (ev.key !== 'Tab') enter();
    },
    onWheelCapture: () => {
      if (entered) onEnter();
    },
  };
  return { entered, handlers };
}

export function LogsViewLive({
  chatID,
  callID,
  clusterID,
  action,
  onFilterSummary,
}: {
  chatID: string;
  callID: string;
  clusterID: string;
  action: LogsViewAction;
  /** Called with how much of the view the user's filter shows; null while it shows everything. */
  onFilterSummary?: (summary: FilterSummary | null) => void;
}) {
  const { claimView, releaseView } = useLogWindows();
  // An action never changes, but each frame of a streaming answer carries a new copy, which
  // would draw the whole viewer again.
  const [opened] = useState(action);
  const [viewport] = useState(createLogViewportHandle);
  const [timestampChoices, setTimestampChoices] = useState<TimestampChoices>({});
  const [feed, setFeed] = useState<LogFeed | null>(null);
  useSettleTimestampChoices(timestampChoices, setTimestampChoices);

  useEffect(() => () => releaseView(viewport), [releaseView, viewport]);
  const { entered, handlers } = useEntered(() => claimView({ chatId: chatID, callId: callID, viewport }));

  return (
    <div
      data-testid="logs-live"
      data-active={entered}
      role="group"
      aria-label="Live logs"
      className={cn(BOX_CLASS, entered && 'border-muted-foreground/50')}
      style={{ height: LIVE_PX }}
      {...handlers}
    >
      <LogViewer
        clusterId={clusterID}
        query={opened}
        openAt={opened.anchor}
        pinToEnd={opened.pinToEnd}
        viewport={viewport}
        timestampChoices={timestampChoices}
        onTimestampChoicesChange={setTimestampChoices}
        takesWheel={entered}
        toolbarEnd={<ExpandIconButton chatID={chatID} callID={callID} clusterID={clusterID} />}
        onFeed={setFeed}
        onFilterSummary={onFilterSummary}
      />
      <div
        data-testid="logs-live-footer"
        className="flex h-6 shrink-0 items-center gap-1.5 border-t bg-app-bar px-3 text-[11px] font-medium"
      >
        {feed && <LogFeedStatus feed={feed} />}
      </div>
    </div>
  );
}
