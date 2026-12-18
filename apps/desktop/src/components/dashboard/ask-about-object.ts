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

// Ask about this <kind>: the dashboard's right sidebar on a new chat, with a line naming the
// object waiting in its box. The names are the cluster's words, so they land only in the
// editable box, every invisible or reordering character spelled out: one Send gives them to
// the model as the user's own, and a textarea draws such a character as nothing. The line
// does not name the cluster: it joins the new chat's draft on the cluster Ask ran on, which
// no other cluster's composer reads.
// A new chat's glance words its question about a problem pod the same way.
import { useNavigate } from '@tanstack/react-router';
import { useCallback } from 'react';

import { useActiveCluster } from '@/lib/active-cluster';
import { useAppendChatDraft, useChatOutbox } from '@/lib/chat-outbox';
import { apiGroupOf } from '@/lib/dashboard-resources';
import type { ObjectRef } from '@/lib/object-actions';
import type { ProblemPod } from '@/lib/overview';
import { useRightSidebar } from '@/lib/right-sidebar';
import { visibleTitle } from '@/lib/visible-text';

/**
 * The draft's line: `About <Kind> <namespace>/<name>: `, without the namespace for a
 * cluster-scoped object. A kind in a dotted API group, which every CRD's is, adds its
 * resource and group, since two groups can each define a Widget.
 */
export function askDraft({ apiVersion, resource, kind, namespace, name }: ObjectRef): string {
  const group = apiGroupOf(apiVersion);
  const what = group.includes('.') ? `${kind} (${resource}.${group})` : kind;
  const path = namespace ? `${namespace}/${name}` : name;
  return `About ${visibleTitle(what)} ${visibleTitle(path)}: `;
}

/** A new chat's question about a problem pod: `Why is pod <name> in <namespace> <status>?` */
export function whyDraft({ name, namespace, status }: Pick<ProblemPod, 'name' | 'namespace' | 'status'>): string {
  return `Why is pod ${visibleTitle(name)} in ${visibleTitle(namespace)} ${visibleTitle(status.label)}?`;
}

/**
 * `ask` opens the sidebar on a new dashboard chat whose draft names an object, and sends
 * nothing. `canAsk` is false until the window's cluster is ready on a live list, since a
 * replay can delete a held record and strand the draft under it, and while the new chat's
 * first send holds its draft: Ask then does nothing.
 */
export function useAskAboutObject() {
  const appendDraft = useAppendChatDraft();
  const { clusterID, ready } = useActiveCluster();
  const newChatIdle = useChatOutbox('dashboard', null, clusterID).send.status === 'idle';
  const canAsk = clusterID !== undefined && ready && newChatIdle;
  const navigate = useNavigate();
  const { show } = useRightSidebar();
  // Stable across the outbox's changes, so a table's actions column is not rebuilt per keystroke.
  const ask = useCallback(
    (object: ObjectRef) => {
      if (!canAsk) return;
      appendDraft('dashboard', clusterID, askDraft(object));
      show();
      void navigate({ to: '.', search: (prev) => ({ ...prev, chat: undefined }) });
    },
    [appendDraft, clusterID, canAsk, show, navigate],
  );
  return { ask, canAsk };
}
