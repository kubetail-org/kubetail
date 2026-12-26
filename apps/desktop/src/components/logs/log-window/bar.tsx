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

// A log window's title bar: the viewer's toolbar, which the viewer portals into the bar's
// slot, with its filter toggle and playback controls at the left and its grep box, View popover and *Move back to chat* at the right
// end, and the view's sources after the controls, then how much of them the filter shows. The
// slot is `display: contents`, so the parts are the grid's
// items. The sources open a popover with the cluster and what the view reads; the native
// title names the cluster too. It has no menu, omnibox or history. macOS keeps its traffic
// lights, which `window_manager.rs` centres in this bar's 40px; the frameless platforms get
// `WindowControls` and no `AppMenu`, so `Ctrl+N`/`Ctrl+Q` do nothing here.
import { Button } from '@kubetail/ui/elements/button';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { Separator } from '@kubetail/ui/elements/separator';
import { cn } from '@kubetail/ui/lib/utils';
import { ScrollText } from 'lucide-react';

import { FilterNote } from '@/components/logs/filter-note';
import type { FilterSummary } from '@/components/logs/log-viewer';
import { LogsViewDetails } from '@/components/logs/logs-view-details';
import { TRAFFIC_LIGHT_GUTTER } from '@/components/primitives/traffic-light-gutter';
import { VisibleText } from '@/components/primitives/visible-text';
import { WindowControls } from '@/components/primitives/window-controls';
import { displayName } from '@/lib/clusters';
import type { Cluster } from '@/lib/clusters';
import type { LogsViewAction } from '@/lib/logs-view';
import { isMacOS } from '@/lib/platform';
import { dismissPopupsOnNativeWindowDrag } from '@/lib/window-drag';

function listenForDragPresses(el: HTMLDivElement) {
  el.addEventListener('pointerdown', dismissPopupsOnNativeWindowDrag);
  return () => el.removeEventListener('pointerdown', dismissPopupsOnNativeWindowDrag);
}

type LogsWindowBarProps = {
  cluster: Cluster | undefined;
  /** What the view reads, undefined while it has none to show. */
  action: LogsViewAction | undefined;
  /** Named in place of the sources while there is no action, as for an object with no log view. */
  name?: string;
  /** How much of the view the user's filter shows; null while it shows everything. */
  filtered?: FilterSummary | null;
  /** Takes the element the viewer portals its toolbar into. */
  toolbarSlotRef?: (el: HTMLDivElement | null) => void;
};

export function LogsWindowBar({ cluster, action, name, filtered = null, toolbarSlotRef }: LogsWindowBarProps) {
  const mac = isMacOS();
  // `deep`, as the app bar is: every pixel drags, and the buttons still click. A press
  // that drags never ends in a click, so `dismissPopupsOnNativeWindowDrag` clicks for it,
  // closing the toolbar's open popover. It listens natively: React bubbles a press on the
  // portaled toolbar through the viewer, never through this bar.
  const sources = action?.sources ?? [];
  const [first] = sources;
  return (
    <div
      ref={listenForDragPresses}
      data-testid="logs-window-bar"
      data-tauri-drag-region="deep"
      // The title's column takes the room the others leave, so it gives way first. On macOS the
      // bar itself starts past the traffic lights, so a title with no toolbar clears them too.
      className={cn(
        'grid h-10 shrink-0 transform-gpu grid-cols-[auto_minmax(0,1fr)_auto_auto] items-center bg-app-bar',
        mac ? 'pr-2' : 'pl-2',
      )}
      style={mac ? { paddingLeft: TRAFFIC_LIGHT_GUTTER } : undefined}
    >
      <div ref={toolbarSlotRef} data-testid="logs-window-toolbar" className="contents" />
      <div
        data-testid="logs-window-title"
        className="col-start-2 row-start-1 flex min-w-0 items-center pr-3 pl-2 text-sm"
      >
        {(action !== undefined || name !== undefined || cluster !== undefined) && (
          <Separator orientation="vertical" className="mr-1.5 h-4 self-center!" />
        )}
        {action && first && (
          <Popover>
            <PopoverTrigger
              render={<Button variant="ghost" size="sm" className="h-7 min-w-0 shrink px-1.5 font-normal" />}
            >
              <ScrollText aria-hidden className="text-muted-foreground" />
              <span data-testid="logs-window-sources" className="truncate font-medium text-foreground">
                <VisibleText text={first.name} />
                {sources.length > 1 && ` and ${sources.length - 1} more`}
              </span>
            </PopoverTrigger>
            <PopoverContent
              align="start"
              data-testid="logs-window-details"
              className="max-h-(--available-height) w-auto max-w-120 overflow-y-auto"
            >
              {cluster && (
                <p
                  data-testid="logs-window-cluster"
                  className="mb-1 text-xs font-medium wrap-break-word text-foreground"
                >
                  <VisibleText text={displayName(cluster)} />
                </p>
              )}
              <LogsViewDetails action={action} />
            </PopoverContent>
          </Popover>
        )}
        {action && filtered && <FilterNote summary={filtered} className="shrink-0 px-1.5" />}
        {/* With no popover to name it, the cluster is drawn here: it tells this window from another
            cluster's with a source of one name, and stays when the view is gone. */}
        {!action && (name !== undefined || cluster !== undefined) && (
          <div className="flex min-w-0 items-center gap-1.5 px-1.5">
            <ScrollText aria-hidden className="size-4 shrink-0 text-muted-foreground" />
            {name !== undefined && (
              <span data-testid="logs-window-sources" className="min-w-0 truncate font-medium text-foreground">
                <VisibleText text={name} />
              </span>
            )}
            {cluster && (
              <span data-testid="logs-window-cluster" className="min-w-0 truncate text-muted-foreground">
                <VisibleText text={displayName(cluster)} />
              </span>
            )}
          </div>
        )}
      </div>
      {!mac && (
        <div className="col-start-4 ml-2 flex self-stretch">
          <WindowControls />
        </div>
      )}
    </div>
  );
}
