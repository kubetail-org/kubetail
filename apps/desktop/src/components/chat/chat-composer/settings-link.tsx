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

// The last row of a composer popup: a way to the Settings pane that holds what
// the popup shows. The caller closes its popup as it opens the pane.
import { Button } from '@kubetail/ui/elements/button';
import { Settings } from 'lucide-react';

export function SettingsLink({ pane, onClick }: { pane: 'Permissions' | 'Sandbox'; onClick: () => void }) {
  return (
    <div className="border-t p-1.5">
      <Button
        type="button"
        variant="ghost"
        size="sm"
        className="w-full justify-start gap-2 px-2.5 font-normal text-muted-foreground"
        onClick={onClick}
      >
        <Settings aria-hidden />
        Open Settings › {pane}
      </Button>
    </div>
  );
}
