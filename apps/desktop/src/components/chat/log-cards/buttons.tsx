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

// Where a transcript card's view is drawn, and the button that opens it in a log window.
// The three cards that can show a view (`view-card.tsx`, `read-card.tsx`,
// `watch-card.tsx`) share these.
import { Button } from '@kubetail/ui/elements/button';
import { AppWindow, ExternalLink, SquareArrowDownLeft } from 'lucide-react';

import type { AppMode } from '@/lib/app-mode';
import { APP_BAR_HOVER_CLASS } from '@/lib/control-style';
import { useLogWindows } from '@/lib/log-windows';

export type ViewPlace = 'card' | 'window';

/** Where a call's view is drawn. Only chat mode opens log windows. */
export function useViewPlace(chatID: string, callID: string, mode: AppMode): ViewPlace {
  const { windowOf } = useLogWindows();
  return mode === 'chat' && windowOf(chatID, callID) ? 'window' : 'card';
}

// Opens a call's log window, once the chat's cluster is known and the provider is ready.
function useOpenView(chatID: string, callID: string, clusterID: string | undefined) {
  const { ready, open } = useLogWindows();
  return {
    disabled: clusterID === undefined || !ready,
    onClick: () => clusterID !== undefined && open({ clusterId: clusterID, chatId: chatID, callId: callID }),
  };
}

/**
 * A card's button for its view, in chat mode alone. `label` names it (Expand, View
 * around this) while the card has no window: it opens one, once the chat's cluster is
 * known and the provider is ready. While a window shows the view, the card says so,
 * with Show window to surface it.
 */
export function LogsViewButtons({
  label,
  place,
  chatID,
  callID,
  clusterID,
}: {
  label: string;
  place: ViewPlace;
  chatID: string;
  callID: string;
  clusterID: string | undefined;
}) {
  const { ready, focus } = useLogWindows();
  const openView = useOpenView(chatID, callID, clusterID);
  if (place === 'window') {
    return (
      <div className="flex shrink-0 items-center gap-2">
        <span className="opacity-70">Showing in a window</span>
        <Button variant="outline" size="sm" disabled={!ready} onClick={() => focus(chatID, callID)}>
          Show window
        </Button>
      </div>
    );
  }
  return (
    <Button variant="outline" size="sm" className="shrink-0" {...openView}>
      {label}
    </Button>
  );
}

/** The live card's Expand, an icon at the end of its viewer's toolbar. */
export function ExpandIconButton({ chatID, callID, clusterID }: { chatID: string; callID: string; clusterID: string }) {
  const openView = useOpenView(chatID, callID, clusterID);
  return (
    <Button variant="ghost" size="icon-sm" className={APP_BAR_HOVER_CLASS} aria-label="Expand" {...openView}>
      <ExternalLink aria-hidden />
    </Button>
  );
}

/** The buttons of a view that is in a window: surface it, or close it and draw the view here. */
export function MovedViewButtons({ chatID, callID }: { chatID: string; callID: string }) {
  const { ready, focus, close } = useLogWindows();
  const look = { variant: 'ghost', size: 'icon-sm', className: APP_BAR_HOVER_CLASS, disabled: !ready } as const;
  return (
    <div className="flex shrink-0 items-center gap-1">
      <Button {...look} aria-label="Show window" title="Show window" onClick={() => focus(chatID, callID)}>
        <AppWindow aria-hidden />
      </Button>
      <Button {...look} aria-label="Move back to chat" title="Move back to chat" onClick={() => close(chatID, callID)}>
        <SquareArrowDownLeft aria-hidden />
      </Button>
    </div>
  );
}
