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

// The problem pods: failing before pending, the longest-standing first. Each row's menu is
// the Pods table's, its YAML in the page's dialog and its logs in a log window. In a narrow
// card the Namespace and Since columns give way, so the problem and the menu stay in view,
// and the namespace joins the owner line.

import { ActionsMenu } from '@/components/dashboard/actions-menu';
import { useAskAboutObject } from '@/components/dashboard/ask-about-object';
import { ObjectStatusPill } from '@/components/dashboard/object-status-pill';
import { Elapsed } from '@/components/primitives/elapsed';
import { VisibleText } from '@/components/primitives/visible-text';
import { PODS_GVR } from '@/lib/gvr';
import { useLogWindows } from '@/lib/log-windows';
import { disabledActions, rowMenuItems } from '@/lib/object-actions';
import type { ObjectAction, ObjectRef } from '@/lib/object-actions';
import { podOwnerLine } from '@/lib/overview';
import type { Overview, ProblemPod } from '@/lib/overview';
import { visibleTitle } from '@/lib/visible-text';

import { OverviewCard } from './card';
import type { CardColumn } from './card';

// The fixed columns need 432px before Object has any, so they show from the `@xl` (576px)
// card up.
const WIDE_ONLY = 'hidden @xl:block';
const WIDE_HIDDEN = '@xl:hidden';

// The Overview page's card lists as many rows as its neighbours; a new chat's pill, all the
// server sends.
const CARD_ROWS = 3;

function since({ sinceMs, sinceSeen }: ProblemPod) {
  return Number.isNaN(sinceMs) ? (
    '—'
  ) : (
    <span title={sinceSeen ? 'First seen by Kubetail; it may have begun earlier' : undefined}>
      <Elapsed since={sinceMs} />
    </span>
  );
}

function columns(
  onAction: (action: ObjectAction, pod: ProblemPod) => void,
  disabled: readonly ObjectAction[],
): CardColumn<ProblemPod>[] {
  return [
    {
      key: 'object',
      header: 'Object',
      cell: (pod) => {
        const owner = podOwnerLine(pod);
        return (
          <div className="flex flex-col gap-0.5">
            <div className="truncate font-mono text-primary" title={visibleTitle(pod.name)}>
              <VisibleText text={pod.name} />
            </div>
            <div className="truncate text-muted-foreground" title={visibleTitle(owner)}>
              <span className={WIDE_HIDDEN}>
                <VisibleText text={pod.namespace} />
                {' · '}
              </span>
              <VisibleText text={owner} />
            </div>
          </div>
        );
      },
    },
    {
      key: 'namespace',
      header: 'Namespace',
      className: WIDE_ONLY,
      cell: ({ namespace }) => (
        <span title={visibleTitle(namespace)}>
          <VisibleText text={namespace} />
        </span>
      ),
    },
    {
      key: 'problem',
      header: 'Problem',
      cell: ({ status }) => <ObjectStatusPill label={status.label} verdict={status.verdict} />,
    },
    {
      key: 'since',
      header: 'Since',
      className: WIDE_ONLY,
      cell: since,
    },
    {
      key: 'actions',
      header: '',
      cell: (pod) => (
        <ActionsMenu
          items={rowMenuItems(PODS_GVR)}
          kind="Pod"
          name={pod.name}
          disabled={disabled}
          onAction={(action) => onAction(action, pod)}
        />
      ),
    },
  ];
}

const emptyLine = (syncing: boolean) => (syncing ? 'No problem pods found yet' : 'Nothing needs attention');

type NeedsAttentionProps = {
  problems?: Overview['problems'];
  syncing?: boolean;
  onViewYaml: (object: ObjectRef) => void;
};

export function NeedsAttention({ problems, syncing = false, onViewYaml }: NeedsAttentionProps) {
  const total = problems?.count ?? 0;
  const { ready: logsReady, openObject } = useLogWindows();
  const { ask, canAsk } = useAskAboutObject();
  const onAction = (action: ObjectAction, { uid, namespace, name }: ProblemPod) => {
    const object = { ...PODS_GVR, kind: 'Pod', uid, namespace, name };
    if (action === 'yaml') onViewYaml(object);
    else if (action === 'logs') openObject(object);
    else ask(object);
  };
  return (
    <OverviewCard
      title="Needs attention"
      count={total}
      grid="grid-cols-[minmax(0,1fr)_120px_28px] @xl:grid-cols-[minmax(0,1fr)_130px_170px_56px_28px]"
      columns={columns(onAction, disabledActions({ logs: logsReady, ask: canAsk }))}
      rows={problems?.rows.slice(0, CARD_ROWS)}
      total={total}
      rowKey={(p) => p.uid}
      empty={emptyLine(syncing)}
      link={{ label: 'Open Pods', resource: 'pods' }}
    />
  );
}
