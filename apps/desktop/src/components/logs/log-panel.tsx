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
// The log view the right sidebar draws in chat mode: a header naming what the
// focused view reads, *Open in window*, a close that collapses the sidebar, and the
// viewer under them. The panel does not scroll; the viewer owns its scroller.
import { Button } from '@kubetail/ui/elements/button';
import { cn } from '@kubetail/ui/lib/utils';
import { ExternalLink, X } from 'lucide-react';

import { AnchorLine } from '@/components/logs/anchor-line';
import { Names, SourceLine } from '@/components/logs/log-source-line';
import { LogViewer } from '@/components/logs/log-viewer';
import { VisibleText } from '@/components/primitives/visible-text';
import type { LogViewportHandle } from '@/lib/log-viewport';
import type { LogsView, LogsViewAction } from '@/lib/logs-view';
import { type TimestampChoices, TimestampChoicesProvider } from '@/lib/timestamp-settings';

// What the action reads beyond its first source's name: every source, the filters and
// where it opens. The header lists it, and a log window's bar shows it in a popover.
// `wrap` breaks a long line instead of cutting it short.
export function LogsViewDetails({ action, wrap = false }: { action: LogsViewAction; wrap?: boolean }) {
  const { sources, filters, anchor, pinToEnd } = action;
  const line = wrap ? 'break-words' : 'truncate';
  const detail = cn(line, 'text-xs text-muted-foreground');
  return (
    <>
      <ul className="text-xs text-muted-foreground">
        {sources.map((source) => (
          <li key={`${source.namespace}/${source.kind}/${source.name}`} className={line}>
            <SourceLine source={source} />
          </li>
        ))}
      </ul>
      {filters.map(({ field, values }) => (
        <p key={field} className={detail}>
          {field.toLowerCase()}: <Names names={values} />
        </p>
      ))}
      <p className={detail}>
        <AnchorLine anchor={anchor} />
        {pinToEnd && ', pinned to the end'}
      </p>
    </>
  );
}

// `grep` is the viewer's, which its toolbar can change from the action's. Each button
// draws only with its handler.
export function LogsViewHeader({
  view,
  grep,
  onClose,
  onOpenInWindow,
}: {
  view: Pick<LogsView, 'action'>;
  grep: string;
  onClose?: () => void;
  onOpenInWindow?: () => void;
}) {
  const { sources } = view.action;
  const [first] = sources;
  const more = sources.length - 1;
  return (
    <header className="flex items-start gap-2 border-b p-4">
      <div className="min-w-0 flex-1 text-sm">
        <h2 className="truncate font-semibold">
          Logs: <SourceLine source={first} />
          {more > 0 && ` and ${more} more`}
        </h2>
        <LogsViewDetails action={view.action} />
        {grep !== '' && (
          <p className="truncate text-xs text-muted-foreground">
            matching{' '}
            <span className="font-mono">
              /<VisibleText text={grep} />/
            </span>
          </p>
        )}
      </div>
      {onOpenInWindow && (
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label="Open in window"
          title="Open in window"
          onClick={onOpenInWindow}
        >
          <ExternalLink aria-hidden />
        </Button>
      )}
      {onClose && (
        <Button variant="ghost" size="icon-sm" aria-label="Close log view" onClick={onClose}>
          <X aria-hidden />
        </Button>
      )}
    </header>
  );
}

const NO_CHOICES: TimestampChoices = {};

export function LogsViewPanel({
  view,
  viewport,
  onClose,
  onOpenInWindow,
  onGrepApplied,
  onTimestampChoicesChange,
  locked = false,
}: {
  view: LogsView;
  viewport: LogViewportHandle;
  onClose: () => void;
  /** Absent until the log windows' provider is ready, which hides the button. */
  onOpenInWindow?: () => void;
  /** Called with each grep the user applies from the viewer's toolbar. */
  onGrepApplied: (grep: string) => void;
  onTimestampChoicesChange: (choices: TimestampChoices) => void;
  /** Whether the view is moving to a window, which takes its grep and choices as they are. */
  locked?: boolean;
}) {
  const grep = view.grep ?? view.action.grep;
  const timestampChoices = view.timestampChoices ?? NO_CHOICES;
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <TimestampChoicesProvider choices={timestampChoices}>
        <LogsViewHeader view={view} grep={grep} onClose={onClose} onOpenInWindow={onOpenInWindow} />
      </TimestampChoicesProvider>
      {/* Keyed on the call: a new call lands at its anchor, a re-render of the same
          call leaves the user where they scrolled. */}
      <LogViewer
        key={view.callId}
        clusterId={view.clusterId}
        query={{ ...view.action, grep }}
        openAt={view.action.anchor}
        pinToEnd={view.action.pinToEnd}
        viewport={viewport}
        onGrepApplied={onGrepApplied}
        timestampChoices={timestampChoices}
        onTimestampChoicesChange={onTimestampChoicesChange}
        locked={locked}
      />
    </div>
  );
}
