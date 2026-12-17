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

// Investigate in chat: a new chat on a notification's cluster, with a draft that names
// the notification. The draft is the cluster's words, so it only lands in the editable
// box, every invisible or reordering character spelled out: one Send gives it to the
// model as the user's own, and a textarea draws such a character as nothing.
import { useNavigate } from '@tanstack/react-router';

import { useActiveKubeContext } from '@/lib/active-kube-context';
import { useAppendChatDraft, useChatOutbox } from '@/lib/chat-outbox';
import type { Incident } from '@/lib/incidents';
import { useLogsView } from '@/lib/logs-view';
import type { Notification } from '@/lib/notifications';
import { visibleTitle } from '@/lib/visible-text';

/** The draft: the notification's title, then its body, cluster, resource and start, a line each. */
export function investigationDraft(
  notification: Notification,
  clusterName: string | undefined,
  incident: Incident | null | undefined,
): string {
  return [
    `Investigate this notification: ${visibleTitle(notification.title)}`,
    visibleTitle(notification.body),
    clusterName && `Cluster: ${visibleTitle(clusterName)}`,
    incident && `Resource: ${visibleTitle(incident.subjectLabel)}`,
    `Started: ${notification.occurredAt}`,
  ]
    .filter(Boolean)
    .join('\n');
}

/**
 * `reachable` is whether the window can switch to a kube context: one the kubeconfig
 * holds and the Local Server keeps enabled. Any other falls back to the default, and
 * the chat would open on another cluster than the draft names. `newChatIdle` is whether
 * the new chat on `clusterID` has no send in flight or held: one that lands moves the composer to the
 * chat it created and leaves the draft behind, and a held one keeps the box read-only
 * with Retry resending its own text. `investigate` starts a new chat on such a context
 * with `draft` joined onto what is waiting in that cluster's box. A switch of cluster
 * leaves the namespace scope and the focused log view, as the cluster picker's does.
 */
export function useInvestigateInChat(clusterID: string | undefined) {
  const appendDraft = useAppendChatDraft();
  const newChatIdle = useChatOutbox('chat', null, clusterID).send.status === 'idle';
  const navigate = useNavigate();
  const { context, contexts } = useActiveKubeContext();
  const { clear: clearView } = useLogsView();
  const reachable = (kubeContext: string) => contexts.some((c) => c.name === kubeContext);
  const investigate = (kubeContext: string, draft: string) => {
    /* v8 ignore next -- a reachable context is a cluster's; this narrows its type */
    if (clusterID === undefined) return;
    appendDraft('chat', clusterID, draft);
    const switching = kubeContext !== context;
    if (switching) clearView();
    void navigate({
      to: '/chat',
      search: (prev) => ({
        ...prev,
        kubeContext,
        chat: undefined,
        namespace: switching ? undefined : prev.namespace,
      }),
    });
  };
  return { reachable, newChatIdle, investigate };
}
