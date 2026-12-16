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

// The All / Unread toggles of the inbox and the bell's popup.
import { Button } from '@kubetail/ui/elements/button';
import { cn } from '@kubetail/ui/lib/utils';

export function UnreadToggles({
  unreadOnly,
  onChange,
  unreadLabel = 'Unread',
  className,
}: {
  unreadOnly: boolean;
  onChange: (unreadOnly: boolean) => void;
  unreadLabel?: string;
  className?: string;
}) {
  return (
    <div role="group" aria-label="Show" className={cn('flex gap-0.5', className)}>
      {[false, true].map((value) => (
        <Button
          key={String(value)}
          variant={unreadOnly === value ? 'secondary' : 'ghost'}
          size="sm"
          aria-pressed={unreadOnly === value}
          onClick={() => onChange(value)}
        >
          {value ? unreadLabel : 'All'}
        </Button>
      ))}
    </div>
  );
}
