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

// Chat mode's right sidebar while no log view is focused: what a chat works from. The
// instructions and memories are its cluster's, which is the window's: chat mode draws a
// chat only in its own cluster's window, so the panel shows nothing of a chat its pane
// does not draw. The workspace is the chat's own folder in the Local Server's data
// directory, which the webview cannot open.
import { useParams } from '@tanstack/react-router';
import { Brain, FolderClosed, StickyNote } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';
import type { ReactNode } from 'react';
import { useId } from 'react';

import { useActiveCluster } from '@/lib/active-cluster';
import { useDialog } from '@/lib/dialog';
import { hasSnapshot } from '@/lib/graphql/use-folded-subscription';
import { useMemories } from '@/lib/memories';
import { useRoutedChatCluster } from '@/lib/routed-chat';

import { ContextPanelPermissions } from './context-panel-permissions';
import { ContextPopover } from './context-popover';
import { RunningDock } from './running-dock';

// A line of the panel, pressable when it opens something.
function Row({
  icon: Icon,
  label,
  value,
  onClick,
}: {
  icon: LucideIcon;
  label: string;
  value?: ReactNode;
  onClick?: () => void;
}) {
  const className = 'flex h-8 w-full items-center gap-2.5 rounded-md px-2 text-sm';
  // The space parts the label from the value in the row's accessible name; the flex row
  // draws none.
  const body = (
    <>
      <Icon className="size-4 shrink-0 text-muted-foreground" aria-hidden />
      <span className="text-foreground">{label}</span>{' '}
      {value !== undefined && <span className="ml-auto text-muted-foreground">{value}</span>}
    </>
  );
  return (
    <li>
      {onClick ? (
        <button type="button" className={`${className} hover:bg-accent`} onClick={onClick}>
          {body}
        </button>
      ) : (
        <div className={className}>{body}</div>
      )}
    </li>
  );
}

export function ContextPanel() {
  // `strict: false`: the panel sits in the layout, beside whichever chat route is drawn.
  const { chatId } = useParams({ strict: false });
  const { clusterID, standing } = useActiveCluster();
  const { memories, phase } = useMemories(clusterID);
  const { openDialog } = useDialog();
  // A new chat is the window's. An open one is the pane's to vouch for, in the cluster
  // the window still reads: its report lands a commit after the window's cluster moves.
  const drawnIn = useRoutedChatCluster(chatId);
  // The window's cluster is known once its record is held, or once a live list says it
  // has none. An undefined `clusterID` is otherwise no answer yet: the URL's ID may be
  // still on its way, and Memory would open on every cluster in its place.
  const resolved = clusterID !== undefined || standing === 'none-selected' || standing === 'no-clusters';
  const inScope = resolved && (chatId === undefined || (drawnIn !== null && drawnIn === clusterID));
  // Settings › Memory on this cluster, whose instructions and memories the count includes.
  const openMemory = inScope
    ? () => openDialog('settings', clusterID ? { tab: 'Memory', clusterId: clusterID } : 'Memory')
    : undefined;
  let workspace;
  if (inScope) workspace = chatId === undefined ? 'New chat' : 'This chat';
  const headingId = useId();

  return (
    <section aria-labelledby={headingId} className="flex min-h-0 flex-1 flex-col border-l bg-background">
      {/* Keeps its last rows in reach as the dock below it grows. */}
      <div className="min-h-24 flex-1 overflow-y-auto px-4">
        <div className="py-5">
          <div className="mb-1 flex h-6 items-center justify-between">
            <h2 id={headingId} className="text-[13px] font-medium text-muted-foreground">
              Context
            </h2>
            <ContextPopover />
          </div>
          <ul className="-mx-2 flex flex-col gap-1">
            <Row icon={StickyNote} label="Instructions" onClick={openMemory} />
            <Row
              icon={Brain}
              label="Memory"
              value={inScope && hasSnapshot(phase) ? memories.length : undefined}
              onClick={openMemory}
            />
            <Row icon={FolderClosed} label="Workspace" value={workspace} />
          </ul>
          {inScope && chatId !== undefined && <ContextPanelPermissions chatID={chatId} clusterID={clusterID} />}
        </div>
      </div>
      {/* Below the scroller, at a height of its own, so a card coming or going moves nothing
          in it: Revoke shows on hover, and a shift under the pointer would revoke another
          permission. */}
      <RunningDock chatID={inScope ? (chatId ?? null) : undefined} />
    </section>
  );
}
