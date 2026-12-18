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

import { cn } from '@kubetail/ui/lib/utils';
import { RotateCw } from 'lucide-react';

// The app's one mark for "syncing": a turning arrow, held still under reduced motion. It takes
// the colour of the text around it.
export function SyncingIcon({ className, strokeWidth }: { className?: string; strokeWidth?: number }) {
  return (
    <RotateCw
      aria-hidden
      data-testid="syncing-icon"
      strokeWidth={strokeWidth}
      className={cn('shrink-0 animate-spin motion-reduce:animate-none', className)}
    />
  );
}
