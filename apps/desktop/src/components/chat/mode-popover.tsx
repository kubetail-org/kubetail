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

// A permission-mode button: the composer's, naming the mode the chat's next run starts
// with, or a running task's card's, naming that run's. Its popup sets it; Auto is not
// offered. Nothing here picks a mode but the user's click on its row.
import { Button } from '@kubetail/ui/elements/button';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { Check, ChevronDown } from 'lucide-react';
import { useState } from 'react';

import type { PermissionMode } from '@/gql/graphql';
import { CARD_CHIP_CLASS } from '@/lib/control-style';
import { MODES } from '@/lib/permission-modes';
import { usePermissionModes } from '@/lib/permission-settings';
import { NEXT_RUN } from '@/lib/when-settings-apply';
import type { SettingsScope } from '@/lib/when-settings-apply';

import { SettingsLink } from './settings-link';

const labelOf = (mode: PermissionMode) => MODES.find((m) => m.value === mode)?.label;

type ClusterMode = {
  /**
   * The mode Settings › Permissions gives the cluster, which a new chat starts
   * with: undefined until the Local Server says.
   */
  clusterMode: PermissionMode | undefined;
  /** Whether `clusterMode` is current, not the last one held through a reconnect. */
  live: boolean;
  /** Why the settings could not be read, while they cannot. */
  readError: string | null;
  retry: () => void;
};

/** The mode `clusterID` starts a new chat with. */
export function useClusterMode(clusterID: string | undefined): ClusterMode {
  const { targets, live, readError, retry } = usePermissionModes();
  const kube = targets?.find((t) => t.target === 'Kubernetes');
  const clusterMode =
    !kube || clusterID === undefined
      ? undefined
      : (kube.accounts.find((a) => a.clusterID === clusterID)?.mode ?? kube.defaultMode);
  return { clusterMode, live, readError, retry };
}

type ModePopoverProps = {
  /**
   * The chat's mode, the one a chat not yet started is created with, or a running
   * task's: undefined until it is known.
   */
  mode: PermissionMode | undefined;
  /** A set or a send is in flight, a held send's mode is drawn, or the mode may be out of date: nothing here changes it. */
  disabled?: boolean;
  onPick: (mode: PermissionMode) => void;
  /** Opens Settings › Permissions. */
  onOpenSettings: () => void;
  /** Whose mode this sets: the chat's next run by default. */
  scope?: SettingsScope;
};

// The composer's trigger: its box is wide enough for the longest mode's word, so the button
// keeps its width whichever mode it names and while it names none: the model
// picker beside it keeps its place.
const TRIGGER = 'min-w-20 shrink-0 px-1 text-sm font-normal text-muted-foreground';

export function ModePopover({ mode, disabled = false, onPick, onOpenSettings, scope = NEXT_RUN }: ModePopoverProps) {
  const [open, setOpen] = useState(false);
  // A menu open as the button is disabled closes, and stays closed after.
  if (open && disabled) setOpen(false);
  // Until the mode is first known, the button holds its place, disabled and naming none.
  if (mode === undefined) {
    return <Button type="button" variant="ghost" size="sm" className={TRIGGER} aria-label="Permission mode" disabled />;
  }
  const pick = (value: PermissionMode) => {
    setOpen(false);
    if (value !== mode) onPick(value);
  };
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size={scope.chip ? 'xs' : 'sm'}
            className={scope.chip ? CARD_CHIP_CLASS : TRIGGER}
            aria-label={`Permission mode: ${labelOf(mode)}`}
          />
        }
        disabled={disabled}
      >
        {labelOf(mode)}
        {scope.chip && <ChevronDown aria-hidden className="size-3" />}
      </PopoverTrigger>
      <PopoverContent align="end" side="top" sideOffset={8} className="flex w-80 flex-col p-0">
        <p className="px-4 pt-3.5 pb-2 text-sm font-medium">Permission mode</p>
        <ul className="flex flex-col gap-0.5 px-2 pb-2">
          {MODES.map(({ value, label, line, disabled: comingSoon }) => {
            const picked = value === mode;
            return (
              <li key={value}>
                <button
                  type="button"
                  aria-pressed={picked}
                  disabled={comingSoon}
                  className={`flex w-full items-start gap-2 rounded-md px-2 py-1.5 text-left enabled:hover:bg-accent enabled:hover:text-accent-foreground disabled:opacity-50 ${picked ? 'bg-border' : ''}`}
                  onClick={() => pick(value)}
                >
                  <span className="mt-0.5 flex size-4 shrink-0">
                    {picked && <Check className="size-4" aria-hidden />}
                  </span>
                  <span className="flex min-w-0 flex-col">
                    <span className="flex items-baseline gap-2 text-sm font-medium">
                      {label}
                      {comingSoon && <span className="text-xs font-normal text-muted-foreground">Coming soon</span>}
                    </span>
                    {line && <span className="text-xs text-muted-foreground">{line}</span>}
                  </span>
                </button>
              </li>
            );
          })}
        </ul>
        <p className="px-4 pb-3 text-xs text-muted-foreground">{scope.closing}</p>
        <SettingsLink
          pane="Permissions"
          onClick={() => {
            setOpen(false);
            onOpenSettings();
          }}
        />
      </PopoverContent>
    </Popover>
  );
}

type OutsideModePopoverProps = Pick<ModePopoverProps, 'disabled' | 'onOpenSettings' | 'scope'>;

// The mode button while the chat or the task runs outside the sandbox. No mode
// reaches what a command sends there: every command asks before it runs. The mode
// is kept, and applies again once it is back in the sandbox.
export function OutsideModePopover({ disabled = false, onOpenSettings, scope = NEXT_RUN }: OutsideModePopoverProps) {
  const [open, setOpen] = useState(false);
  if (open && disabled) setOpen(false);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size={scope.chip ? 'xs' : 'sm'}
            className={scope.chip ? CARD_CHIP_CLASS : TRIGGER}
            aria-label="Permission mode: Manual"
          />
        }
        disabled={disabled}
      >
        Manual
        {scope.chip && <ChevronDown aria-hidden className="size-3" />}
      </PopoverTrigger>
      <PopoverContent align="end" side="top" sideOffset={8} className="flex w-80 flex-col p-0">
        <div className="flex flex-col gap-1 px-4 pt-3.5 pb-3">
          <p className="text-sm font-medium">Permission mode</p>
          <p className="text-xs text-muted-foreground">
            Outside the sandbox, every command asks you first, reads included, then runs as you. Turn the sandbox on to
            pick a mode.
          </p>
          <p className="text-xs text-muted-foreground">{scope.closing}</p>
        </div>
        <SettingsLink
          pane="Permissions"
          onClick={() => {
            setOpen(false);
            onOpenSettings();
          }}
        />
      </PopoverContent>
    </Popover>
  );
}
