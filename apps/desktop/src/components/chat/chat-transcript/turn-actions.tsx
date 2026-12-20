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

import { Button } from '@kubetail/ui/elements/button';
import { Pencil, RefreshCw } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';
import ReactTimeAgo from 'react-timeago';

import { CopyButton } from '@/components/primitives/copy-button';
import { VisibleText } from '@/components/primitives/visible-text';
import { SMALL_ICON_STROKE } from '@/lib/control-style';
import { formatTimeTitle, timestampMs } from '@/lib/timestamp-format';
import { useTimestampStyle } from '@/lib/timestamp-settings';

// Shown while the turn, the `group/turn` around it, is hovered or holds focus.
const ON_HOVER = 'opacity-0 group-focus-within/turn:opacity-100 group-hover/turn:opacity-100';

// Reload or Edit, disabled with nothing to call.
function TurnAction({ icon: Icon, label, onClick }: { icon: LucideIcon; label: string; onClick?: () => void }) {
  return (
    <Button type="button" variant="ghost" size="icon-xs" aria-label={label} disabled={!onClick} onClick={onClick}>
      <Icon aria-hidden="true" strokeWidth={SMALL_ICON_STROKE} />
    </Button>
  );
}

function TimeAgo({ at, className = '' }: { at: string; className?: string }) {
  const style = useTimestampStyle();
  const ms = timestampMs(at);
  return (
    <span className={`text-xs text-muted-foreground ${className}`}>
      {/* react-timeago draws nothing for a time it cannot read. */}
      {Number.isNaN(ms) ? <VisibleText text={at} /> : <ReactTimeAgo date={ms} title={formatTimeTitle(at, style)} />}
    </span>
  );
}

// The row under a turn. Every turn reserves its 24px, so showing it moves nothing.
// A question's row is right-aligned under its bubble and shown on hover; an
// answer's is shown on hover, except the last answer's buttons, which are always
// shown. An answer still working keeps the row empty.
export function TurnActions({
  mine,
  text,
  createdAt,
  last = false,
  working = false,
  onReload,
  onEdit,
}: {
  /** The user's question, rather than an answer. */
  mine: boolean;
  text: string;
  createdAt: string;
  last?: boolean;
  /** The answer's turn has not finished. */
  working?: boolean;
  /** Asks the chat again from this turn's question. Absent while it cannot. */
  onReload?: () => void;
  /** Edits the question, then asks again from it. Absent while it cannot. */
  onEdit?: () => void;
}) {
  if (mine) {
    return (
      <div className="-mr-0.5 h-6">
        <div className={`flex items-center gap-2 ${ON_HOVER}`}>
          <TimeAgo at={createdAt} />
          <div className="flex gap-0.5">
            <TurnAction icon={RefreshCw} label="Reload" onClick={onReload} />
            <TurnAction icon={Pencil} label="Edit" onClick={onEdit} />
            <CopyButton text={text} label="Copy message" disabled={text === ''} />
          </div>
        </div>
      </div>
    );
  }
  if (working) return <div className="h-6" />;
  return (
    <div className="h-6 pl-0.5">
      <div className={`flex items-center gap-2 ${last ? '' : ON_HOVER}`}>
        <div className="flex gap-0.5">
          <CopyButton text={text} label="Copy answer" disabled={text === ''} />
          <TurnAction icon={RefreshCw} label="Reload" onClick={onReload} />
        </div>
        <TimeAgo at={createdAt} className={last ? ON_HOVER : ''} />
      </div>
    </div>
  );
}
