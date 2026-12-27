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

// The switch between a chat's next run, or one running task, working in the sandbox
// and outside it. Leaving the sandbox is said in a dialog before it is done; coming
// back needs no warning. It draws the value it is handed and never its own.
import { Button } from '@kubetail/ui/elements/button';
import { Switch } from '@kubetail/ui/elements/switch';
import { useState } from 'react';

import { Dialog } from '@/components/primitives/dialog';
import { NEXT_RUN, sentences } from '@/lib/when-settings-apply';
import type { SettingsScope } from '@/lib/when-settings-apply';

type SandboxSwitchProps = {
  /** `SandboxSettings.enabled`, undefined until the chat is known. */
  enabled: boolean | undefined;
  disabled: boolean;
  onSwitch: (enabled: boolean) => void;
  scope?: SettingsScope;
};

export function SandboxSwitch({ enabled, disabled, onSwitch, scope = NEXT_RUN }: SandboxSwitchProps) {
  const [confirming, setConfirming] = useState(false);

  const confirm = () => {
    setConfirming(false);
    onSwitch(false);
  };

  return (
    <>
      {/* Until the chat is known, it reads as a chat starts: in the sandbox. */}
      <Switch
        aria-label={`Run ${scope.owner} in the sandbox`}
        checked={enabled !== false}
        disabled={enabled === undefined || disabled}
        onCheckedChange={(inside) => (inside ? onSwitch(true) : setConfirming(true))}
      />
      <Dialog
        open={confirming}
        onOpenChange={(open) => !open && setConfirming(false)}
        title={`Run ${scope.owner}'s commands outside the sandbox?`}
        description={sentences(
          'Every command will run as you, with your files, your credentials and the network, after you approve it.',
          "Kubetail's sandbox will not confine it.",
          scope.sideChange,
          scope.confirmApplies,
        )}
      >
        <div className="flex justify-end gap-2">
          <Button type="button" variant="outline" onClick={() => setConfirming(false)}>
            Cancel
          </Button>
          <Button type="button" onClick={confirm}>
            Run outside the sandbox
          </Button>
        </div>
      </Dialog>
    </>
  );
}
