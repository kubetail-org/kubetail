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

// The Context panel's Permission grants: per platform, the allow rules that decided one of
// the chat's actions, how often, and how many that apply went unused. A plain read needs
// no rule, so none is listed. Each can be revoked
// here: a chat's own at once, an always rule after a confirm, since it reaches every
// chat. Rules are read at every decision, so a revoke reaches the next action of every
// turn running now; another rule or the chat's mode may still allow it.
import { Button } from '@kubetail/ui/elements/button';
import { Separator } from '@kubetail/ui/elements/separator';
import { cn } from '@kubetail/ui/lib/utils';
import { Eye, KeyRound, Network, Pencil, ShieldUser, Trash2 } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';
import { useId, useState } from 'react';

import { Dialog } from '@/components/primitives/dialog';
import { VisibleText } from '@/components/primitives/visible-text';
import type { PermissionAccessLevel, PermissionTarget } from '@/gql/graphql';
import { useChatPermissions } from '@/lib/chat-permissions';
import type { ChatPermissionRuleUse, ChatPermissionTarget } from '@/lib/chat-permissions';
import { CLOUD_PLATFORM_NAMES } from '@/lib/chats';
import { useDialog } from '@/lib/dialog';
import { snapshotState } from '@/lib/graphql/use-folded-subscription';
import { useSandboxCloudAccess } from '@/lib/sandbox-cloud-access';
import { visibleTitle } from '@/lib/visible-text';

// The panel is about the chat's own cluster, so Kubernetes is named for it.
function platformName(target: PermissionTarget): string {
  return target === 'Kubernetes' ? 'Cluster' : CLOUD_PLATFORM_NAMES[target];
}

// Blank once every grant that applies was used.
function unusedCount({ unused }: ChatPermissionTarget): string {
  return unused > 0 ? `${unused} unused` : '';
}

function lowerFirst(text: string): string {
  return text.charAt(0).toLowerCase() + text.slice(1);
}

// What a rule allows. A label can stay the same across an edit, so a confirm compares these.
const RULE_FIELDS = [
  'effect',
  'accessLevel',
  'principal',
  'target',
  'scope',
  'service',
  'operation',
  'resource',
] as const satisfies readonly (keyof ChatPermissionRuleUse['rule'])[];

function sameRule(a: ChatPermissionRuleUse['rule'], b: ChatPermissionRuleUse['rule']): boolean {
  return RULE_FIELDS.every((field) => a[field] === b[field]);
}

// Each grant leads with its access level, the first thing to weigh before a revoke. An
// allow rule holds Write, DataRead or AccessControl alone; the rest are here for the type.
const LEVEL_ICONS: Record<PermissionAccessLevel, { icon: LucideIcon; name: string; className: string }> = {
  Write: { icon: Pencil, name: 'Write', className: 'text-muted-foreground' },
  DataRead: { icon: KeyRound, name: 'Data read', className: 'text-warning' },
  AccessControl: { icon: ShieldUser, name: 'Access control', className: 'text-warning' },
  Destructive: { icon: Trash2, name: 'Destructive', className: 'text-destructive' },
  Read: { icon: Eye, name: 'Read', className: 'text-muted-foreground' },
  Reach: { icon: Network, name: 'Reach', className: 'text-muted-foreground' },
};

function PermissionItem({ use, onRevoke }: { use: ChatPermissionRuleUse; onRevoke: () => void }) {
  const level = LEVEL_ICONS[use.rule.accessLevel];
  const Icon = level.icon;
  return (
    <li className="group/row -mx-2 flex items-center gap-2.5 rounded-md px-2 py-1 focus-within:bg-secondary hover:bg-secondary">
      <Icon role="img" aria-label={level.name} className={cn('size-4 shrink-0', level.className)} />
      <div className="min-w-0 flex-1">
        <p className="text-sm wrap-anywhere text-foreground">
          <VisibleText text={use.label} />
        </p>
        <p className="text-xs text-muted-foreground">
          {use.place === 'Chat' ? 'This chat' : 'Always'} · {use.uses} {use.uses === 1 ? 'use' : 'uses'}
          {/* Drawn only while the row is hovered or focused, so the label takes the row's width.
              Hidden, it takes no press: a tap with no hover would revoke a chat's grant unseen. */}
          <span
            data-testid="revoke-action"
            className="pointer-events-none opacity-0 group-focus-within/row:pointer-events-auto group-focus-within/row:opacity-100 group-hover/row:pointer-events-auto group-hover/row:opacity-100"
          >
            {' · '}
            <Button
              type="button"
              variant="link"
              aria-label={`Revoke: ${visibleTitle(use.label)}`}
              className="h-auto p-0 text-xs font-normal text-muted-foreground hover:text-foreground"
              onClick={onRevoke}
            >
              Revoke
            </Button>
          </span>
        </p>
      </div>
    </li>
  );
}

export function ContextPanelPermissions({
  chatID,
  clusterID,
}: {
  chatID: string | undefined;
  clusterID: string | undefined;
}) {
  const { targets, phase, revoke } = useChatPermissions(chatID);
  const { platforms, readFailed } = useSandboxCloudAccess();
  const { openDialog } = useDialog();
  // The always rule the confirm was last opened for, with its platform. It outlives the
  // close, so the dialog keeps its text while it animates out.
  const [confirming, setConfirming] = useState<{
    use: ChatPermissionRuleUse;
    target: PermissionTarget;
    open: boolean;
  } | null>(null);
  const headingId = useId();

  // A confirm stands for the rule it drew. An edit keeps a rule's id, so the confirm
  // closes once the rule is removed or edited, in any window.
  const live = confirming && targets?.flatMap((t) => t.used).find((u) => u.rule.id === confirming.use.rule.id);
  const confirmOpen = Boolean(confirming?.open && live && sameRule(live.rule, confirming.use.rule));

  // A platform shows while a grant applies to it, a cloud one only while its switch is on
  // in a build that has it. One with none would say only that every change there asks.
  const shown = (targets ?? []).filter(
    ({ target, applicable }) =>
      applicable > 0 && (target === 'Kubernetes' || platforms?.some((p) => p.target === target && p.enabled)),
  );
  // A cloud grant that applies while its switch is unknown may yet show: until the switch
  // is read, the panel cannot say no grant applies.
  const cloudUnknown =
    platforms === undefined &&
    (targets ?? []).some(({ target, applicable }) => target !== 'Kubernetes' && applicable > 0);
  const seeAll = () => openDialog('settings', clusterID ? { tab: 'Permissions', clusterId: clusterID } : 'Permissions');
  const askToRevoke = (use: ChatPermissionRuleUse, target: PermissionTarget) => {
    if (use.place === 'Chat') void revoke(use);
    else setConfirming({ use, target, open: true });
  };

  return (
    <>
      <Separator className="my-2" />
      <section aria-labelledby={headingId}>
        <div className="mb-1 flex h-6 items-center justify-between">
          <h2 id={headingId} className="text-[13px] font-medium text-muted-foreground">
            Permission grants
          </h2>
          <Button
            type="button"
            variant="link"
            className="h-auto p-0 text-[13px] font-normal text-muted-foreground"
            onClick={seeAll}
          >
            See all
          </Button>
        </div>
        {/* A chat not yet started watches nothing, so it has nothing to fail. */}
        {chatID === undefined ? (
          <p className="text-[13px] text-muted-foreground">No grants used yet.</p>
        ) : (
          snapshotState(phase) === 'failed' && (
            <p className="text-[13px] text-muted-foreground">The chat’s permissions could not be read.</p>
          )
        )}
        {readFailed && cloudUnknown && (
          <p className="text-[13px] text-muted-foreground">The cloud platforms’ switches could not be read.</p>
        )}
        {targets && shown.length === 0 && !cloudUnknown && (
          <p className="text-[13px] text-muted-foreground">No grants apply to this chat.</p>
        )}
        <ul className="flex flex-col">
          {shown.map((platform) => (
            <li key={platform.target}>
              <div className="flex h-8 items-center gap-2.5 text-[13px] text-muted-foreground">
                <span>{platformName(platform.target)}</span>
                <span className="ml-auto">{unusedCount(platform)}</span>
              </div>
              {platform.used.length > 0 && (
                <ul aria-label={platformName(platform.target)} className="mb-1 flex flex-col">
                  {platform.used.map((use) => (
                    <PermissionItem key={use.rule.id} use={use} onRevoke={() => askToRevoke(use, platform.target)} />
                  ))}
                </ul>
              )}
            </li>
          ))}
        </ul>
      </section>
      {confirming && (
        <Dialog
          open={confirmOpen}
          onOpenChange={(open) => setConfirming({ ...confirming, open })}
          title="Revoke for every chat?"
          description={
            <>
              This removes the rule that lets agents <VisibleText text={lowerFirst(confirming.use.label)} /> in every
              chat{confirming.target === 'Kubernetes' && ' on this cluster'}, including the turns running now.
            </>
          }
        >
          <div className="flex justify-end gap-2">
            <Button type="button" variant="outline" onClick={() => setConfirming({ ...confirming, open: false })}>
              Cancel
            </Button>
            <Button
              type="button"
              variant="destructive"
              onClick={() => {
                void revoke(confirming.use);
                setConfirming({ ...confirming, open: false });
              }}
            >
              Revoke
            </Button>
          </div>
        </Dialog>
      )}
    </>
  );
}
