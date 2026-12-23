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

// The composer's sandbox button and its popup. The button says what the chat's
// next run starts with: the sandbox, with full network access or without, or the
// user's machine. The popup sets the chat's sandbox and each capability it has, full
// network access first, then the build's cloud platforms, and holds a way to
// Settings › Sandbox. Leaving the sandbox and turning full network access on each confirm in a dialog.
import { Button } from '@kubetail/ui/elements/button';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { Switch } from '@kubetail/ui/elements/switch';
import { Tooltip, TooltipContent, TooltipTrigger } from '@kubetail/ui/elements/tooltip';
import { Container, Globe, Lock, TriangleAlert } from 'lucide-react';
import { useState } from 'react';
import type { ReactNode } from 'react';

import { useSandboxCloudAccess } from '@/lib/sandbox-cloud-access';
import { CLOUD_CAPABILITIES } from '@/lib/sandbox-settings';
import type { SandboxSettings, SandboxSettingsPatch } from '@/lib/sandbox-settings';

import { FullNetworkSwitch } from './full-network-switch';
import { SandboxSwitch } from './sandbox-switch';
import { SettingsLink } from './settings-link';
import { APPLIES_FROM, RUNNING_WORK_KEEPS } from './when-settings-apply';

/** What the button says while a change of the chat's sandbox is unconfirmed. */
const UPDATING = {
  badge: undefined,
  label: 'Sandbox',
  name: 'Sandbox, updating',
  tooltip: 'Sandbox · Updating',
} as const;

/** What the button says of a chat: its badge, the label drawn, its accessible name and its tooltip. */
function buttonOf({ enabled, capabilities }: SandboxSettings, fullNetworkAvailable: boolean | undefined) {
  if (!enabled) {
    return {
      badge: 'outside',
      label: 'Sandbox disabled',
      name: 'Sandbox disabled',
      tooltip: 'Sandbox disabled · Commands run on your machine',
    } as const;
  }
  const label = 'Sandbox';
  if (!capabilities.fullNetwork) {
    return {
      badge: 'lock',
      label,
      name: 'Sandbox, full network off',
      tooltip: 'Sandbox enabled · Full network off',
    } as const;
  }
  if (fullNetworkAvailable === false) {
    return {
      badge: 'lock',
      label,
      name: 'Sandbox, full network unavailable',
      tooltip: 'Sandbox enabled · Full network unavailable',
    } as const;
  }
  return {
    badge: 'globe',
    label,
    name: 'Sandbox, full network on',
    tooltip: 'Sandbox enabled · Full network on',
  } as const;
}

// A warning while the chat runs outside the sandbox; else a container, badged once
// the chat is known with whether its commands have full network access.
function SandboxIcon({ badge }: { badge: ReturnType<typeof buttonOf>['badge'] | undefined }) {
  if (badge === 'outside') return <TriangleAlert aria-hidden className="size-4 shrink-0 text-warning" />;
  return (
    <span className="relative size-4 shrink-0" aria-hidden>
      <Container className="size-4" />
      {badge && (
        // The background's colour round the badge parts it from the container.
        <span className="absolute -right-1 -bottom-1 rounded-full bg-background p-px">
          {badge === 'globe' ? <Globe className="size-2.5 text-info" /> : <Lock className="size-2.5 text-success" />}
        </span>
      )}
    </span>
  );
}

/** A switch under its name, over the line that says what it does. */
function Row({ name, line, children }: { name: string; line: string | undefined; children: ReactNode }) {
  return (
    <div className="flex flex-col gap-1">
      <div className="flex items-center justify-between gap-3">
        <p className="text-sm font-medium">{name}</p>
        {children}
      </div>
      {line !== undefined && <p className="text-xs text-muted-foreground">{line}</p>}
    </div>
  );
}

/** What a capability's row says outside the sandbox, where its value is kept. */
const ASLEEP = 'Applies when the sandbox is on.';

function fullNetworkLineOf(
  { enabled, capabilities }: SandboxSettings,
  fullNetworkAvailable: boolean | undefined,
  fullNetworkReason: string,
) {
  if (!enabled) return ASLEEP;
  if (fullNetworkAvailable === false)
    return `Full network access is unavailable on this computer: ${fullNetworkReason}`;
  const reach = capabilities.fullNetwork
    ? 'Commands can reach any server on the internet or your local network, but not services on this computer.'
    : 'Commands can reach only your cluster and the cloud platforms you allow.';
  return `${reach} Applies ${APPLIES_FROM}`;
}

/** `allowed` is the platform's switch in Settings, undefined while it is not known. */
function cloudLineOf(name: string, enabled: boolean, allowed: boolean | undefined, readFailed: boolean) {
  if (!enabled) return ASLEEP;
  if (readFailed) return "Couldn't load whether Settings › Sandbox allows it.";
  if (allowed === undefined) return 'Checking Settings › Sandbox…';
  if (!allowed) return 'Off in Settings › Sandbox';
  return `Sandboxed commands can use ${name} as you. Applies ${APPLIES_FROM}`;
}

type CloudRowsProps = {
  sandbox: SandboxSettings;
  locked: boolean;
  onSwitch: (patch: SandboxSettingsPatch) => void;
};

/** A row per cloud platform the build has. Its own component, so the switches' watch runs only while the popup is open. */
function CloudRows({ sandbox: { enabled, capabilities }, locked, onSwitch }: CloudRowsProps) {
  const { platforms, readFailed } = useSandboxCloudAccess();
  return CLOUD_CAPABILITIES.map(({ capability, target, name }) => {
    const on = capabilities[capability];
    if (on == null) return null;
    // Undefined while the watch has no answer, when on waits as it does for a platform turned off.
    const allowed = platforms?.find((p) => p.target === target)?.enabled;
    return (
      <Row key={capability} name={name} line={cloudLineOf(name, enabled, allowed, readFailed)}>
        <Switch
          aria-label={`Let this chat's commands use ${name}`}
          checked={on}
          // Off is always allowed in the sandbox, so a platform left on can still go.
          disabled={locked || !enabled || (!on && allowed !== true)}
          onCheckedChange={(next) => onSwitch({ capabilities: { [capability]: next } })}
        />
      </Row>
    );
  });
}

type SandboxPopoverProps = {
  /** The open chat's sandbox, or what a chat not yet started is created with. Undefined until it is known. */
  sandbox: SandboxSettings | undefined;
  /** Whether the stored sandbox may differ from `sandbox`: the button then says neither side. */
  pending?: boolean;
  /** Whether the machine can give a sandboxed command full network access. Undefined until Local-Server says. */
  fullNetworkAvailable: boolean | undefined;
  /** Why it cannot, in Local-Server's words. */
  fullNetworkReason: string;
  /** Whether a send holds what is drawn, so nothing here changes it. */
  locked: boolean;
  onSwitch: (patch: SandboxSettingsPatch) => void;
  /** Opens Settings › Sandbox. */
  onOpenSettings: () => void;
};

export function SandboxPopover({
  sandbox,
  pending = false,
  fullNetworkAvailable,
  fullNetworkReason,
  locked,
  onSwitch,
  onOpenSettings,
}: SandboxPopoverProps) {
  const [open, setOpen] = useState(false);
  const button = sandbox && (pending ? UPDATING : buttonOf(sandbox, fullNetworkAvailable));
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <Tooltip>
        <TooltipTrigger
          render={
            <PopoverTrigger
              render={
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  className="shrink-0 gap-1.5 px-1.75 text-sm font-normal text-muted-foreground"
                />
              }
              disabled={sandbox === undefined}
            />
          }
          aria-label={button?.name}
        >
          <SandboxIcon badge={button?.badge} />
          {/* Read, not drawn, where the composer's settings row is narrow: the icon says it. */}
          <span className="@max-[15rem]/settings:sr-only">{button?.label ?? 'Sandbox'}</span>
        </TooltipTrigger>
        {button && <TooltipContent>{button.tooltip}</TooltipContent>}
      </Tooltip>
      <PopoverContent align="start" sideOffset={8} className="flex max-h-(--available-height) w-80 flex-col p-0">
        <div className="relative flex min-h-0 flex-col gap-3 overflow-y-auto px-4 pt-3.5 pb-3">
          {/* Only what holds whatever the network, the machine or the user's imports say. */}
          <Row
            name="Sandbox"
            line={
              sandbox &&
              (sandbox.enabled ? 'Commands run in an isolated sandbox.' : 'Commands run on your machine as you.')
            }
          >
            <SandboxSwitch enabled={sandbox?.enabled} disabled={locked} onSwitch={(enabled) => onSwitch({ enabled })} />
          </Row>
          <Row
            name="Full network access"
            line={sandbox && fullNetworkLineOf(sandbox, fullNetworkAvailable, fullNetworkReason)}
          >
            <FullNetworkSwitch
              fullNetwork={sandbox?.capabilities.fullNetwork}
              available={fullNetworkAvailable}
              disabled={locked || sandbox?.enabled === false}
              onSwitch={(fullNetwork) => onSwitch({ capabilities: { fullNetwork } })}
            />
          </Row>
          {sandbox && <CloudRows sandbox={sandbox} locked={locked} onSwitch={onSwitch} />}
          <p className="text-xs text-muted-foreground">{RUNNING_WORK_KEEPS}</p>
        </div>
        <SettingsLink
          pane="Sandbox"
          onClick={() => {
            setOpen(false);
            onOpenSettings();
          }}
        />
      </PopoverContent>
    </Popover>
  );
}
