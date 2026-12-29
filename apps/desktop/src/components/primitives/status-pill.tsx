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

// The webview's one status pill: a @kubetail/ui badge holding a tone's dot and a label. A wrapper
// picks its props and adds no class, so two pills cannot drift apart.
import { Badge } from '@kubetail/ui/elements/badge';
import { cn } from '@kubetail/ui/lib/utils';

import { StatusDot } from '@/components/primitives/status-dot';
import { VisibleText } from '@/components/primitives/visible-text';
import { type Tone, drawnTone } from '@/lib/tone';
import { visibleTitle } from '@/lib/visible-text';

const VARIANT: Record<Tone, 'destructive' | 'warning' | 'success' | 'secondary'> = {
  error: 'destructive',
  attention: 'warning',
  ok: 'success',
  muted: 'secondary',
};

// `syncing` turns the dot into the syncing arrow and draws the badge in `drawnTone`; `data-tone`
// keeps the tone itself. An `ok` badge is green only when `tinted`: in a table, a green
// background on every healthy row is noise.
export function StatusPill({
  label,
  tone,
  syncing = false,
  tinted = false,
}: {
  label: string;
  tone: Tone;
  syncing?: boolean;
  tinted?: boolean;
}) {
  const drawn = drawnTone(tone, syncing);
  const variant = drawn === 'ok' && !tinted ? 'secondary' : VARIANT[drawn];
  return (
    <Badge
      variant={variant}
      data-tone={tone}
      title={visibleTitle(label)}
      className={cn('max-w-full', variant === 'secondary' && 'text-foreground')}
    >
      <StatusDot tone={tone} syncing={syncing} />
      <span className="truncate">
        <VisibleText text={label} />
      </span>
    </Badge>
  );
}
