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

// A log window's title bar: the cluster's name and the view's sources, around the viewer's
// toolbar, which the viewer portals into the bar's slot. The slot is `display: contents`, so
// its parts are items of the bar's row and `order` places them: the jump and the playback
// pill before the title, the grep box and the View popover after it. The sources open a
// popover with what the view reads. It has no menu, omnibox or history. macOS keeps its
// traffic lights, which `window_manager.rs` centres in this bar's 40px; the frameless
// platforms get `WindowControls` and no `AppMenu`, so `Ctrl+N`/`Ctrl+Q` do nothing here.
import { Button } from '@kubetail/ui/elements/button';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { cn } from '@kubetail/ui/lib/utils';

import { LogsViewDetails } from '@/components/logs/log-panel';
import { TrafficLightGutter } from '@/components/primitives/traffic-light-gutter';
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
  /** Takes the element the viewer portals its toolbar into. */
  toolbarSlotRef?: (el: HTMLDivElement | null) => void;
};

export function LogsWindowBar({ cluster, action, name, toolbarSlotRef }: LogsWindowBarProps) {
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
      className={cn('flex h-10 shrink-0 transform-gpu items-center bg-app-bar', mac ? 'pr-2' : 'pl-2')}
    >
      {mac && <TrafficLightGutter />}
      <div ref={toolbarSlotRef} data-testid="logs-window-toolbar" className="contents" />
      <div className="order-3 flex min-w-0 flex-1 items-center gap-1 pl-3 text-sm">
        {cluster && (
          <span data-testid="logs-window-cluster" className="min-w-0 truncate font-medium text-foreground">
            <VisibleText text={displayName(cluster)} />
          </span>
        )}
        {action && first && (
          <Popover>
            <PopoverTrigger
              render={<Button variant="ghost" size="sm" className="h-7 min-w-0 shrink px-1.5 font-normal" />}
            >
              <span data-testid="logs-window-sources" className="truncate text-muted-foreground">
                <VisibleText text={first.name} />
                {sources.length > 1 && ` and ${sources.length - 1} more`}
              </span>
            </PopoverTrigger>
            <PopoverContent
              align="start"
              data-testid="logs-window-details"
              className="max-h-(--available-height) w-auto max-w-120 overflow-y-auto"
            >
              <LogsViewDetails action={action} wrap />
            </PopoverContent>
          </Popover>
        )}
        {!action && name !== undefined && (
          <span data-testid="logs-window-sources" className="min-w-0 truncate px-1.5 text-muted-foreground">
            <VisibleText text={name} />
          </span>
        )}
      </div>
      {!mac && (
        <div className="order-last ml-2 flex self-stretch">
          <WindowControls />
        </div>
      )}
    </div>
  );
}
