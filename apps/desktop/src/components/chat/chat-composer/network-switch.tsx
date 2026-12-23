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

// The switch between the sandboxed commands of the chat's next run reaching the
// internet and not. Turning it on is said in a dialog before it is done; turning
// it off needs no warning. It draws the value it is handed and never its own.
import { Button } from '@kubetail/ui/elements/button';
import { Switch } from '@kubetail/ui/elements/switch';
import { useState } from 'react';

import { Dialog } from '@/components/primitives/dialog';

import { APPLIES_FROM, RUNNING_WORK_KEEPS } from './when-settings-apply';

type NetworkSwitchProps = {
  /** `SandboxSettings.capabilities.network`, undefined until the chat is known. */
  network: boolean | undefined;
  /** Whether the machine can give a sandboxed command the internet. Undefined until Local-Server says. */
  available: boolean | undefined;
  disabled: boolean;
  onSwitch: (network: boolean) => void;
};

export function NetworkSwitch({ network, available, disabled, onSwitch }: NetworkSwitchProps) {
  const [confirming, setConfirming] = useState(false);

  const confirm = () => {
    setConfirming(false);
    onSwitch(true);
  };

  return (
    <>
      <Switch
        aria-label="Give this chat's commands the internet"
        checked={network === true}
        // Off is always allowed, so a switch left on where network is gone can still go.
        disabled={network === undefined || disabled || (!network && available !== true)}
        onCheckedChange={(on) => (on ? setConfirming(true) : onSwitch(false))}
      />
      <Dialog
        open={confirming}
        onOpenChange={(open) => !open && setConfirming(false)}
        title="Give this chat's commands the internet?"
        description={
          'Commands in this chat can reach any server on the internet, and send it what they read: ' +
          'cluster data, your workspace and any folder you have granted. ' +
          'They still hold no credential and cannot read your other private files. ' +
          'This chat remembers its network setting. If you turn the sandbox off and on again, network comes back on by itself. ' +
          `This applies ${APPLIES_FROM} ${RUNNING_WORK_KEEPS}`
        }
      >
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" onClick={() => setConfirming(false)}>
            Cancel
          </Button>
          <Button type="button" onClick={confirm}>
            Turn network on
          </Button>
        </div>
      </Dialog>
    </>
  );
}
