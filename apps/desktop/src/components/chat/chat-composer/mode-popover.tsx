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

// The composer's permission-mode button. It names the mode the chat's actions
// are decided under: the stricter of the chat's own and its cluster's, as the
// Local Server decides them. Its popup sets the chat's own, which can only
// tighten the cluster's: a mode looser than the cluster allows is drawn
// disabled, and Auto is not offered yet. Nothing here picks a mode but the
// user's click on its row.
import { Button } from '@kubetail/ui/elements/button';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { Check } from 'lucide-react';
import { useState } from 'react';

import { VisibleText } from '@/components/primitives/visible-text';
import type { PermissionMode } from '@/gql/graphql';
import { displayName, useClusters } from '@/lib/clusters';
import { looser, MODES, stricter } from '@/lib/permission-modes';
import { usePermissionModes } from '@/lib/permission-settings';

import { SettingsLink } from './settings-link';

const labelOf = (mode: PermissionMode) => MODES.find((m) => m.value === mode)?.label;

// The button's label, as wide as the widest mode's whichever it names, or none,
// so the button keeps its place while the mode changes or cannot be read. The
// reserved labels are drawn by CSS from `data-label` alone: no text of theirs
// reaches the DOM or a screen reader.
function ModeLabel({ mode }: { mode?: PermissionMode }) {
  return (
    <span className="grid justify-items-end">
      {MODES.map(({ value, label }) => (
        <span
          key={value}
          aria-hidden
          data-label={label}
          className="invisible col-start-1 row-start-1 before:content-[attr(data-label)]"
        />
      ))}
      {mode !== undefined && <span className="col-start-1 row-start-1">{labelOf(mode)}</span>}
    </span>
  );
}

type ClusterMode = {
  /**
   * The mode Settings › Permissions gives the cluster: undefined until the
   * Local Server says, and while its watch reconnects, since a change made
   * meanwhile in any window would not be drawn.
   */
  clusterMode: PermissionMode | undefined;
  /** Why the settings could not be read, while they cannot. */
  readError: string | null;
  retry: () => void;
};

export function useClusterMode(clusterID: string | undefined): ClusterMode {
  const { targets, readError, retry } = usePermissionModes();
  const kube = targets?.find((t) => t.target === 'Kubernetes');
  const clusterMode =
    !kube || clusterID === undefined
      ? undefined
      : (kube.accounts.find((a) => a.clusterID === clusterID)?.mode ?? kube.defaultMode);
  return { clusterMode, readError, retry };
}

type ModePopoverProps = {
  /** The cluster the chat is filed under. */
  clusterID: string | undefined;
  /** The cluster's mode (`useClusterMode`), undefined until the Local Server says. */
  clusterMode: PermissionMode | undefined;
  /**
   * The chat's own mode, or the one a chat not yet started is created with:
   * null while it follows its cluster, undefined until its watch delivers it.
   */
  mode: PermissionMode | null | undefined;
  /** A set or a send is in flight, or a held send's mode is drawn: nothing here changes it. */
  disabled?: boolean;
  onPick: (mode: PermissionMode) => void;
  /** Opens Settings › Permissions. */
  onOpenSettings: () => void;
};

export function ModePopover({
  clusterID,
  clusterMode,
  mode,
  disabled = false,
  onPick,
  onOpenSettings,
}: ModePopoverProps) {
  const [open, setOpen] = useState(false);
  const { clusters } = useClusters();
  const cluster = clusters?.find((c) => c.id === clusterID);
  // Until both modes are known, and while either watch reconnects, a disabled
  // button names no mode in its place, so the model picker beside it stays put.
  if (clusterMode === undefined || mode === undefined) {
    return (
      <Button
        type="button"
        variant="ghost"
        size="sm"
        className="shrink-0 px-1 text-sm font-normal text-muted-foreground"
        aria-label="Permission mode"
        disabled
      >
        <ModeLabel />
      </Button>
    );
  }
  const shown = mode === null ? clusterMode : stricter(mode, clusterMode);
  const name = cluster && <VisibleText text={displayName(cluster)} />;
  // The ticked row is the mode in effect, so a click on it changes nothing: on
  // a chat that follows its cluster it would pin the cluster's mode, which then
  // caps every account the chat acts on.
  const pick = (value: PermissionMode) => {
    setOpen(false);
    if (value !== shown) onPick(value);
  };
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="shrink-0 px-1 text-sm font-normal text-muted-foreground"
            aria-label={`Permission mode: ${labelOf(shown)}`}
          />
        }
        disabled={disabled}
      >
        <ModeLabel mode={shown} />
      </PopoverTrigger>
      <PopoverContent align="end" side="top" sideOffset={8} className="flex w-80 flex-col p-0">
        <p className="px-4 pt-3.5 pb-2 text-sm font-medium">Permission mode</p>
        <ul className="flex flex-col gap-0.5 px-2 pb-2">
          {MODES.map(({ value, label, line, disabled: comingSoon }) => {
            const notAllowed = !comingSoon && looser(value, clusterMode);
            const picked = value === shown;
            return (
              <li key={value}>
                <button
                  type="button"
                  aria-pressed={picked}
                  disabled={comingSoon || notAllowed}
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
                    {(notAllowed || line) && (
                      <span className="text-xs text-muted-foreground">
                        {notAllowed ? <>Not allowed on {name ?? 'its cluster'}.</> : line}
                      </span>
                    )}
                  </span>
                </button>
              </li>
            );
          })}
        </ul>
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

// The mode button while the chat runs outside the sandbox. No mode reaches what
// a command sends there, so none is picked: every command asks before it runs.
export function OutsideModePopover({ onOpenSettings }: { onOpenSettings: () => void }) {
  const [open, setOpen] = useState(false);
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="shrink-0 px-1 text-sm font-normal text-muted-foreground"
            aria-label="Permission mode: Manual"
          />
        }
      >
        Manual
      </PopoverTrigger>
      <PopoverContent align="end" side="top" sideOffset={8} className="flex w-80 flex-col p-0">
        <div className="flex flex-col gap-1 px-4 pt-3.5 pb-3">
          <p className="text-sm font-medium">Permission mode</p>
          <p className="text-xs text-muted-foreground">
            Outside the sandbox, every command asks you first, reads included, then runs as you. Turn the sandbox on to
            pick a mode.
          </p>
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
