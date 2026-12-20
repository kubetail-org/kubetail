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

// The add-context popup, which will list what a message can carry. The Context
// panel opens it from its Add link.
import { Button } from '@kubetail/ui/elements/button';
import { Popover, PopoverContent, PopoverTrigger } from '@kubetail/ui/elements/popover';

import { isWindows } from '@/lib/platform';

export function ContextPopover() {
  return (
    <Popover>
      <PopoverTrigger
        render={
          <Button
            type="button"
            variant="link"
            aria-label="Add context"
            className="h-auto p-0 text-[13px] font-normal text-muted-foreground"
          />
        }
      >
        Add
      </PopoverTrigger>
      <PopoverContent align="end" sideOffset={8} className="w-72">
        <p className="text-sm font-medium">Add context</p>
        <p className="text-sm text-muted-foreground">
          {!isWindows() &&
            'Attach files and folders with the plus button in the message box. Other context sources are coming soon.'}
          {isWindows() && 'Context sources are coming soon.'}
        </p>
      </PopoverContent>
    </Popover>
  );
}
