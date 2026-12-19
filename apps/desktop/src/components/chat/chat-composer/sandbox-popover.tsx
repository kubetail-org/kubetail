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

// The composer's sandbox button. It names where the chat's commands run: an
// open chat's switch as the list watch has it, or where a new chat will start.
// Its popup holds the chat's switch, which confirms leaving the sandbox in a
// dialog, and a way to Settings › Sandbox.
import { Button } from '@kubetail/ui/elements/button';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';
import { BadgeCheck, Container, TriangleAlert } from 'lucide-react';
import { useState } from 'react';

import { SandboxSwitch } from './sandbox-switch';
import { SettingsLink } from './settings-link';

// A warning while the chat runs outside the sandbox; else a container, sealed
// with a check once the chat is known to run inside.
function SandboxIcon({ sandboxDisabled }: { sandboxDisabled: boolean | undefined }) {
  if (sandboxDisabled === true) return <TriangleAlert aria-hidden className="size-4 shrink-0 text-warning" />;
  return (
    <span className="relative size-4 shrink-0" aria-hidden>
      <Container className="size-4" />
      {sandboxDisabled === false && (
        // The seal's outline in the background's colour is the ring that parts it from the container.
        <BadgeCheck className="absolute -right-1 -bottom-1 size-2.5 fill-success text-background" />
      )}
    </span>
  );
}

type SandboxPopoverProps = {
  /**
   * The open chat's switch, or where a chat that has not started is created.
   * Undefined until its watch delivers it.
   */
  sandboxDisabled: boolean | undefined;
  switching: boolean;
  onSwitch: (disabled: boolean) => void;
  /**
   * What is drawn is a held send's, which Retry resends as it is, so nothing
   * here changes it until Retry or Discard.
   */
  held?: boolean;
  /** Opens Settings › Sandbox. */
  onOpenSettings: () => void;
};

export function SandboxPopover({
  sandboxDisabled,
  switching,
  onSwitch,
  held = false,
  onOpenSettings,
}: SandboxPopoverProps) {
  const [open, setOpen] = useState(false);
  const label = sandboxDisabled === true ? 'Sandbox disabled' : 'Sandbox';
  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="shrink-0 gap-1.5 px-1.75 text-sm font-normal text-muted-foreground"
          />
        }
        disabled={sandboxDisabled === undefined}
      >
        <SandboxIcon sandboxDisabled={sandboxDisabled} />
        {/* Read, not drawn, where the composer's settings row is narrow: the icon says it. */}
        <span className="@max-[15rem]/settings:sr-only">{label}</span>
      </PopoverTrigger>
      <PopoverContent align="start" sideOffset={8} className="flex w-80 flex-col p-0">
        <div className="flex flex-col gap-1 px-4 pt-3.5 pb-3">
          <div className="flex items-center justify-between gap-3">
            <p className="text-sm font-medium">Sandbox</p>
            <SandboxSwitch sandboxDisabled={sandboxDisabled} switching={switching || held} onSwitch={onSwitch} />
          </div>
          {/* Only what holds whatever the network switch, the machine or the user's imports say, and
              nothing while a replay leaves the switch unknown. */}
          {sandboxDisabled !== undefined && (
            <p className="text-xs text-muted-foreground">
              {sandboxDisabled ? 'Commands run on your machine as you.' : 'Commands run in an isolated sandbox.'}
            </p>
          )}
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
