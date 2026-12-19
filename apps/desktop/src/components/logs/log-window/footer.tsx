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

// A log window's footer: the viewer's feed on the left (live, paused or ended, and how many
// pods and containers its lines come from), and on a call's window the chat it came from,
// a link that shows that chat.
import { Button } from '@kubetail/ui/elements/button';
import { cn } from '@kubetail/ui/lib/utils';
import { invoke } from '@tauri-apps/api/core';

import type { LogFeed } from '@/components/logs/log-viewer';
import { VisibleText } from '@/components/primitives/visible-text';
import { reportHostActionError } from '@/lib/error-bus';

const STATE_LABELS: Record<LogFeed['state'], string> = {
  loading: 'Loading',
  failed: 'Not loaded',
  live: 'Live',
  paused: 'Paused',
  ended: 'Ended',
};

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? '' : 's'}`;

function showChat() {
  invoke('log_window_show_chat').catch(reportHostActionError);
}

function Feed({ feed }: { feed: LogFeed }) {
  return (
    <>
      <span
        aria-hidden
        className={cn('size-1.5 shrink-0 rounded-full', feed.state === 'live' ? 'bg-success' : 'bg-muted-foreground')}
      />
      <span className="truncate">
        <span className="text-foreground">{STATE_LABELS[feed.state]}</span>
        {/* Hidden until the first line arrives. */}
        {feed.pods > 0 && (
          <span className="text-muted-foreground">
            {` · ${plural(feed.pods, 'pod')} · ${plural(feed.containers, 'container')}`}
          </span>
        )}
      </span>
    </>
  );
}

type LogsWindowFooterProps = {
  /** The viewer's feed, null while no viewer draws. */
  feed: LogFeed | null;
  /**
   * The chat's title as drawn, null while it is not known yet; undefined in a window with no
   * chat to show.
   */
  chatTitle?: string | null;
};

export function LogsWindowFooter({ feed, chatTitle }: LogsWindowFooterProps) {
  return (
    <div
      data-testid="logs-window-footer"
      className="flex h-6 shrink-0 items-center justify-between gap-4 border-t bg-app-bar px-3 text-[11px] font-medium"
    >
      <div data-testid="logs-window-feed" className="flex min-w-0 items-center gap-1.5">
        {feed && <Feed feed={feed} />}
      </div>
      {chatTitle !== undefined && (
        <div className="flex min-w-0 items-center gap-1">
          {chatTitle !== null && <span className="shrink-0 text-muted-foreground">From chat:</span>}
          <Button
            variant="link"
            className="h-auto min-w-0 shrink gap-1 p-0 text-[11px] font-medium text-foreground"
            onClick={showChat}
          >
            <span className="truncate">{chatTitle === null ? 'Show chat' : <VisibleText text={chatTitle} />}</span>
            <span aria-hidden>↗</span>
          </Button>
        </div>
      )}
    </div>
  );
}
