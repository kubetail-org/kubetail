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

// Whether a viewer's lines are coming in, and how many notices it draws over them.
import { cn } from '@kubetail/ui/lib/utils';

import type { LogFeed } from '@/components/logs/log-viewer';

const STATE_LABELS: Record<LogFeed['state'], string> = {
  loading: 'Loading',
  failed: 'Not loaded',
  live: 'Live',
  paused: 'Paused',
  ended: 'Ended',
};

export function LogFeedStatus({ feed }: { feed: LogFeed }) {
  return (
    <>
      <span
        aria-hidden
        className={cn('size-1.5 shrink-0 rounded-full', feed.state === 'live' ? 'bg-success' : 'bg-muted-foreground')}
      />
      <span className="truncate text-foreground">{STATE_LABELS[feed.state]}</span>
      {feed.notices > 0 && (
        <span className="shrink-0 text-muted-foreground">
          · {feed.notices} {feed.notices === 1 ? 'notice' : 'notices'}
        </span>
      )}
    </>
  );
}
