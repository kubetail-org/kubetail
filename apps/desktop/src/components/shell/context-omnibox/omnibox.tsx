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

// The app bar's context omnibox: the address bar of the cluster surface, where the
// cluster is the address. One white pill: on the left the cluster chip, then the
// Chat and Dashboard tabs. In the chip the server icon, carrying the window's
// cluster's verdict, opens its status; the cluster's name beside it opens the cluster
// picker, which switches the window's cluster and leads to the Clusters dialog.
import { Button } from '@kubetail/ui/elements/button';
import { Spinner } from '@kubetail/ui/elements/spinner';
import { cn } from '@kubetail/ui/lib/utils';
import { Server } from 'lucide-react';
import type { ReactNode, RefObject } from 'react';
import { useRef } from 'react';

import { ClusterDot } from '@/components/cluster/cluster-dot';
import { ClusterPicker } from '@/components/cluster/cluster-picker';
import { ClusterStatusPopover } from '@/components/cluster/cluster-status';
import { UnverifiedTLSBadge } from '@/components/cluster/unverified-tls-badge';
import { VisibleText } from '@/components/primitives/visible-text';
import { useActiveCluster } from '@/lib/active-cluster';
import type { ClusterStanding } from '@/lib/active-cluster';
import { clusterHealth } from '@/lib/cluster-health';
import type { Health } from '@/lib/cluster-health';
import { type Cluster, displayName } from '@/lib/clusters';
import { APP_BAR_HOVER_CLASS, APP_BAR_RAISED_CLASS } from '@/lib/control-style';
import { isSwitchable, tlsUnverifiedReason } from '@/lib/kube-config';
import { visibleTitle } from '@/lib/visible-text';

import { ModeTabs } from './mode-tabs';

// Each control's `after` box stretches its hit area over the pill's padding and the gaps
// beside it, so every press in the omnibox, to its drawn edge, lands on a control. It sits
// behind the control's content, so a tooltip there still shows; `isolate` keeps it within
// the control rather than behind the pill's fill.
const HIT_AREA_CLASS = 'relative isolate after:absolute after:-z-10';

// Clears the icon around the dot's corner. A ring in the omnibox's colour would do
// the same, but that colour is translucent in dark mode.
const DOT_CUTOUT = { maskImage: 'radial-gradient(circle at 100% 100%, transparent 6px, black 6.5px)' };

// A narrow omnibox has room for no words but the cluster's name.
const COMPACT_HIDDEN = '@max-[14rem]:hidden';

// The server icon, with the cluster's verdict as a dot in its corner when given one.
function ServerGlyph({ health }: { health?: Health }) {
  return (
    <span data-testid="cluster-glyph" className="relative flex">
      <Server aria-hidden className="size-4" style={health ? DOT_CUTOUT : undefined} />
      {health && (
        <ClusterDot
          tone={health.tone}
          syncing={health.syncing}
          title={health.summary}
          // Centred on the icon's corner, whichever size it draws at.
          className={cn('absolute', health.syncing ? '-right-1.25 -bottom-1.25' : '-right-1 -bottom-1')}
        />
      )}
    </span>
  );
}

// The kubeconfig context the status button reads, or undefined where it draws none.
function statusContext(cluster: Cluster | undefined): string | undefined {
  return cluster && isSwitchable(cluster) ? cluster.spec.source.kubeconfig?.context : undefined;
}

// The server icon as its own control, opening the window's cluster's status: `icon-sm`'s
// 28px, a circle, its icon gray. Its hit area covers the chip's 6px left padding and the
// pill's 4px beside it, half the 2px gap before the trigger, and the 2px above and below it
// in the chip and the pill's 3px past that. The insets count from inside the button's own
// 1px transparent border (the library's, for its focus ring). Under 14rem the chip's
// padding goes, leaving the name room. Only for a switchable record, a held one included:
// the status reads the kubeconfig's context and offers a reconnect Local-Server refuses
// any other. Without one the trigger draws the bare icon.
function StatusButton({ anchorRef }: { anchorRef: RefObject<HTMLElement | null> }) {
  const { cluster } = useActiveCluster();
  const context = statusContext(cluster);
  if (!cluster || context === undefined) return null;

  const health = clusterHealth(cluster);
  return (
    <ClusterStatusPopover anchorRef={anchorRef} context={context} cluster={cluster}>
      <Button
        variant="ghost"
        size="icon-sm"
        aria-label={`Cluster status: ${health.summary}`}
        className={cn(
          HIT_AREA_CLASS,
          'rounded-full text-muted-foreground after:-inset-y-1.5 after:-right-0.5 after:-left-2.75 @max-[14rem]:after:-left-1.25',
          APP_BAR_HOVER_CLASS,
        )}
      >
        <ServerGlyph health={health} />
      </Button>
    </ClusterStatusPopover>
  );
}

// Why a window on a record it holds cannot start a turn there: what the trigger shows
// beside the name, and how its accessible name says it.
const WAITING_WORDS: Partial<Record<ClusterStanding, { shown: string; spoken: string }>> = {
  disabled: { shown: 'Disabled', spoken: 'disabled' },
  'not-from-kubeconfig': { shown: 'Not from kubeconfig', spoken: 'not from kubeconfig' },
  'context-gone': { shown: 'Not in kubeconfig', spoken: 'not in kubeconfig' },
  checking: { shown: 'Checking…', spoken: 'checking' },
  unreadable: { shown: 'Can’t read', spoken: 'can’t read' },
};

// The cluster's name, cluster data: every invisible or reordering character spelled out.
function TriggerName({ text }: { text: string }) {
  return (
    <span data-testid="cluster-trigger-name" className="truncate font-semibold text-foreground">
      <VisibleText text={text} />
    </span>
  );
}

// Words in place of a name, which a narrow omnibox drops, keeping them as the button's name.
function Words({ children }: { children: ReactNode }) {
  return <span className={cn('text-xs text-muted-foreground', COMPACT_HIDDEN)}>{children}</span>;
}

// The rest of the chip after the status button, reading the window's cluster with its TLS
// badge, or what the window waits on. A button of its own, with its own hover: it fills the
// chip's height, its padding 6px on the left and 4px on the right, so a truncated name ends
// just short of the tabs. Its hit area reaches over the pill's 3px above and below, half the
// 2px gap after the status button and the room after the chip, so a press anywhere there
// lands on it; where that room has closed, the tabs, drawn later, take the press. In a
// narrow omnibox the name truncates first and the badge shrinks to its icon, so the warning
// stays; the other words drop, left to the button's name. With no record it also draws the
// bare icon, where the status button would be.
function ClusterTrigger({ anchorRef }: { anchorRef: RefObject<HTMLElement | null> }) {
  const { cluster, standing } = useActiveCluster();
  // Where the status button draws none, the trigger draws the bare icon in its place.
  const hasStatus = statusContext(cluster) !== undefined;
  const waiting = WAITING_WORDS[standing];

  let name: string;
  let label: ReactNode;
  // The held row's endpoint, an unreadable record's included: its last word on TLS stands.
  const entry = cluster?.status.source.kubeconfig?.cluster.entry ?? null;
  const tls = tlsUnverifiedReason(entry) ? ', unverified TLS' : '';
  if (standing === 'ready' && cluster) {
    const clusterName = displayName(cluster);
    // The button's name stands in for everything inside it, the badge's words included.
    name = `Cluster: ${visibleTitle(clusterName)}${tls}`;
    label = (
      <>
        <TriggerName text={clusterName} />
        <UnverifiedTLSBadge entry={entry} collapsible />
      </>
    );
  } else if (waiting) {
    // An unreadable record names its held row, if any.
    const clusterName = cluster ? displayName(cluster) : undefined;
    name = `Cluster: ${clusterName === undefined ? 'unknown' : visibleTitle(clusterName)}, ${waiting.spoken}${tls}`;
    label = (
      <>
        <TriggerName text={clusterName ?? 'Unknown cluster'} />
        <Words>{waiting.shown}</Words>
        <UnverifiedTLSBadge entry={entry} collapsible />
      </>
    );
  } else if (standing === 'connecting') {
    // Said apart from "No kubeconfig", so a stalled first dial does not read as
    // a permanent absence.
    name = 'Cluster: connecting';
    label = (
      <span className="flex items-center gap-1.5 text-xs text-muted-foreground">
        <Spinner size="xs" className="mr-0" />
        <span className={COMPACT_HIDDEN}>Connecting…</span>
      </span>
    );
  } else if (standing === 'gone') {
    name = 'Cluster: removed';
    label = <Words>Cluster removed</Words>;
  } else if (standing === 'unsettled') {
    name = 'Cluster: not picked';
    label = <Words>Choose a cluster</Words>;
  } else if (standing === 'none-selected') {
    name = 'Cluster: none selected';
    label = <Words>No cluster selected</Words>;
  } else {
    name = 'Cluster: no kubeconfig';
    label = <Words>No kubeconfig</Words>;
  }

  return (
    <ClusterPicker anchorRef={anchorRef}>
      <button
        type="button"
        aria-label={name}
        className={cn(
          HIT_AREA_CLASS,
          'flex h-full min-w-0 items-center rounded-full pr-1 after:-inset-y-0.75 after:-right-2',
          APP_BAR_HOVER_CLASS,
          // With no status button, the bare icon takes its place and the hit area its
          // reach over the chip's and the pill's left padding.
          hasStatus ? 'pl-1.5 after:-left-px' : 'after:-left-2.5 @max-[14rem]:after:-left-1',
        )}
      >
        {!hasStatus && (
          <span className="flex size-7 shrink-0 items-center justify-center text-muted-foreground">
            <ServerGlyph />
          </span>
        )}
        <span className="flex min-w-0 items-center gap-2 text-[13px] text-muted-foreground @max-[14rem]:gap-1">
          {label}
        </span>
      </button>
    </ClusterPicker>
  );
}

// The status button and the trigger, 2px apart so their hovers never touch. It never
// shrinks, only caps at its group's width, so the room after it closes before the name
// truncates.
function ClusterChip({ anchorRef }: { anchorRef: RefObject<HTMLElement | null> }) {
  return (
    <div
      data-testid="cluster-chip"
      className="flex h-8 max-w-full shrink-0 items-center gap-0.5 pl-1.5 @max-[14rem]:pl-0"
    >
      <StatusButton anchorRef={anchorRef} />
      <ClusterTrigger anchorRef={anchorRef} />
    </div>
  );
}

export function ContextOmnibox() {
  // Every popover hangs from the omnibox itself, not from the control that opens it.
  const boxRef = useRef<HTMLDivElement>(null);

  return (
    // The container fills the bar's middle column, so the controls compact to the room
    // there is. The pill can't be the container: it fits its content, which an
    // inline-size container can't.
    <div className="@container flex w-full min-w-0 justify-center">
      <div
        ref={boxRef}
        data-testid="context-omnibox"
        // Opts out of the app bar's drag region: this is a control, and pressing
        // it should no more move the window than a browser's address bar.
        data-tauri-drag-region="false"
        // As wide as the cluster's name, 12px of room and the tabs, up to the column, so it
        // grows with the window until the whole name shows. Narrower, the room closes to the
        // trigger's 4px, then the name truncates against the tabs, which keep their width.
        className={cn(
          'flex h-9.5 min-w-0 items-center rounded-full px-1 py-0.75',
          APP_BAR_RAISED_CLASS,
          'bg-white dark:bg-input/30',
        )}
      >
        <div data-testid="cluster-chip-group" className="flex min-w-0 items-center">
          <ClusterChip anchorRef={boxRef} />
          {/* With the trigger's 4px of padding, the 12px of room after the name. */}
          <span aria-hidden className="w-2" />
        </div>
        {/* Its hit area covers the pill's right padding and its 3px above and below. */}
        <ModeTabs className={cn(HIT_AREA_CLASS, 'shrink-0 after:-inset-y-0.75 after:-right-1 after:left-0')} />
      </div>
    </div>
  );
}
