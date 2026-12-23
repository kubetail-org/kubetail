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

// The Sandbox pane's New chats: where a new chat's sandbox starts, for every
// cluster and on one, picked as Memory's scope is. Every cluster's switch is the
// status card's, so its group holds the capabilities alone. A new chat's composer
// starts there, so a change leaves every chat that exists alone. Any change that
// starts new chats outside the sandbox or with full network access, a reset included, is
// said in a dialog first; no other is.
import { Button } from '@kubetail/ui/elements/button';
import { Switch } from '@kubetail/ui/elements/switch';
import { useState } from 'react';

import { useScope } from '@/lib/cluster-scope';
import { useSandboxDefaults, useSandboxDefaultsSwitch } from '@/lib/sandbox-defaults';
import type { SandboxDefaults } from '@/lib/sandbox-defaults';
import { CLOUD_CAPABILITIES } from '@/lib/sandbox-settings';
import type { SandboxSettingsPatch } from '@/lib/sandbox-settings';

import { Group } from './group';
import { CONFIRM_OUTSIDE, NewChatsConfirm } from './new-chats-confirm';
import type { Confirm } from './new-chats-confirm';
import { ScopePicker } from './scope-picker';

/** One default: how a scope draws it, reads it and names it in a change. */
type Setting = {
  label: string;
  /** What the row says of a value. */
  line: (on: boolean) => string;
  /** The scope's default, null or undefined where the build lacks the platform. */
  of: (defaults: SandboxDefaults) => SandboxDefaults['enabled'] | null | undefined;
  patch: (on: boolean) => SandboxSettingsPatch;
  /** The value that widens what a new chat's commands reach, and what is said first. */
  widens?: { to: boolean; confirm: Confirm };
};

const SWITCH: Setting = {
  label: 'Start new chats in the sandbox',
  line: (on) =>
    on
      ? 'New chats run their commands in the sandbox.'
      : 'New chats run their commands as you, with your files, credentials and network, each asking first.',
  of: (defaults) => defaults.enabled,
  patch: (enabled) => ({ enabled }),
  widens: { to: false, confirm: CONFIRM_OUTSIDE },
};

// Where the machine has no full network access the default is kept, and a new chat starts with it off.
const NO_FULL_NETWORK = 'This computer cannot give commands full network access, so new chats start with it off.';

const fullNetworkSetting = (fullNetworkAvailable: boolean | undefined): Setting => ({
  label: 'Start new chats with full network access',
  line: (on) => {
    if (!on) return "New chats' sandboxed commands can reach only your cluster and the cloud platforms you allow.";
    return fullNetworkAvailable === false
      ? NO_FULL_NETWORK
      : "New chats' sandboxed commands can reach any server on the internet or your local network, but not services on this computer.";
  },
  of: (defaults) => defaults.capabilities.fullNetwork,
  patch: (fullNetwork) => ({ capabilities: { fullNetwork } }),
  widens: {
    to: true,
    confirm: {
      title: 'Start new chats with full network access?',
      description: (scope) => {
        const starts = `new chat ${scope} starts with full network access.`;
        return (
          'Commands in these chats can reach any server on the internet or your local network, but not services on this computer. ' +
          'They can send a server what they read: ' +
          'cluster data, your workspace and any folder you have granted. ' +
          'They still hold no credential and cannot read your other private files. ' +
          `${fullNetworkAvailable === false ? `${NO_FULL_NETWORK} Once it can, every ${starts}` : `Every ${starts}`} ` +
          'Chats that exist keep their own setting.'
        );
      },
      action: 'Start with full network access',
    },
  },
});

const CLOUD: Setting[] = CLOUD_CAPABILITIES.map(({ capability, name }) => ({
  label: `Start new chats with ${name} on`,
  line: (on) =>
    on ? `New chats' sandboxed commands can use ${name} as you.` : `New chats' sandboxed commands cannot use ${name}.`,
  of: (defaults) => defaults.capabilities[capability],
  patch: (on) => ({ capabilities: { [capability]: on } }),
}));

type SandboxNewChatsProps = {
  /** Every cluster's default, undefined until its watch answers. */
  everyCluster: SandboxDefaults | undefined;
  /** Whether the machine can give a sandboxed command full network access. Undefined until Local-Server says. */
  fullNetworkAvailable: boolean | undefined;
};

/** Every cluster's capabilities. */
export function SandboxNewChatsEverywhere({ everyCluster, fullNetworkAvailable }: SandboxNewChatsProps) {
  return (
    <Group
      title="New chats"
      lede="What a new chat's sandboxed commands can reach, on a cluster without its own setting, until you change the chat. Chats that exist keep their own settings."
    >
      <ScopeDefaults
        clusterID={null}
        own={everyCluster}
        every={everyCluster}
        settings={[fullNetworkSetting(fullNetworkAvailable), ...CLOUD]}
      />
    </Group>
  );
}

export function SandboxNewChats({ everyCluster, fullNetworkAvailable }: SandboxNewChatsProps) {
  const [picked, setPicked] = useState('');
  const scope = useScope(picked);
  // Until one is picked, the first cluster listed.
  const cluster = scope.cluster ?? scope.present[0] ?? scope.archived[0];
  const { sandboxDefaults: own, live } = useSandboxDefaults(cluster?.id);
  if (!cluster) return null;
  return (
    <Group
      title="New chats on a cluster"
      lede="Where a new chat's sandbox starts on one cluster, in place of the settings above, until you change the chat. Chats that exist keep their own settings."
    >
      <ScopePicker scope={{ ...scope, cluster }} onPick={setPicked} everyCluster={false} />
      {/* Keyed on the cluster, so an open confirm does not carry over to another. */}
      <ScopeDefaults
        key={cluster.id}
        clusterID={cluster.id}
        // Edited only while current: a reset names the value it saw.
        own={live ? own : undefined}
        every={everyCluster}
        settings={[SWITCH, fullNetworkSetting(fullNetworkAvailable), ...CLOUD]}
      />
    </Group>
  );
}

// What a confirm would do: write the scope's own value, or clear it.
type Pending = { confirm: Confirm; apply: () => void };

type ScopeDefaultsProps = {
  /** Null for every cluster. */
  clusterID: string | null;
  own: SandboxDefaults | undefined;
  /** Every cluster's, which says whether a reset confirms. */
  every: SandboxDefaults | undefined;
  settings: Setting[];
};

function ScopeDefaults({ clusterID, own, every, settings }: ScopeDefaultsProps) {
  const { switching, set, clear, everyClusterChanged } = useSandboxDefaultsSwitch(clusterID);
  const [confirming, setConfirming] = useState(false);
  // Kept while the dialog closes, so its words stay up through the exit.
  const [pending, setPending] = useState<Pending>();
  if (!own) return null;

  // A change that widens confirms, even from a value already there: another window
  // may have narrowed it since, and the server checks only where a clear lands.
  const change = ({ widens }: Setting, to: boolean, apply: () => void) => {
    if (widens?.to !== to) {
      apply();
      return;
    }
    setPending({ confirm: widens.confirm, apply });
    setConfirming(true);
  };

  return (
    <>
      <ul className="divide-y rounded-lg border">
        {settings.map((setting) => {
          const { label, line, of, patch } = setting;
          const current = of(own);
          if (!current) return null;
          const everyValue = every && of(every)?.value;
          return (
            <li key={label} className="flex items-center gap-4 px-4 py-3">
              <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="text-sm text-popover-foreground">{label}</span>
                <span className="text-xs text-muted-foreground">
                  {line(current.value)}
                  {clusterID !== null && current.source !== 'Cluster' && " Follows every cluster's setting."}
                </span>
              </div>
              {current.source === 'Cluster' && (
                <Button
                  size="sm"
                  variant="ghost"
                  aria-label={`Use every cluster's: ${label}`}
                  // Disabled until every cluster's value is known, which says whether a reset confirms.
                  disabled={switching || everyValue === undefined}
                  onClick={() =>
                    everyValue !== undefined && change(setting, everyValue, () => clear(patch(everyValue)))
                  }
                >
                  Use every cluster&apos;s
                </Button>
              )}
              <Switch
                aria-label={label}
                checked={current.value}
                disabled={switching}
                onCheckedChange={(on) => change(setting, on, () => set(patch(on)))}
              />
            </li>
          );
        })}
      </ul>
      {/* The server refused a reset that would have landed elsewhere than the dialog said. */}
      {everyClusterChanged && (
        <p className="text-xs text-destructive">Every cluster&apos;s default changed. Check it, then try again.</p>
      )}
      <NewChatsConfirm
        confirm={pending?.confirm}
        clusterID={clusterID}
        open={confirming}
        onOpenChange={setConfirming}
        onConfirm={() => pending?.apply()}
      />
    </>
  );
}
