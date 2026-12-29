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

// One row of the dashboard's resource nav (the mockups' `K8s/NavItem`): a pinned row
// (`top`, with an icon) or a kind inside a group (`kind`). A router `Link` writing the
// `resource` search param, keeping the rest of the search.
import { Link } from '@tanstack/react-router';
import { CircleAlert, type LucideIcon } from 'lucide-react';

import { VisibleText } from '@/components/primitives/visible-text';
import { VERDICT_TONE } from '@/lib/cluster-cached-data-objects';
import type { DashboardResource, NavCounts } from '@/lib/dashboard-resources';
import { TONE } from '@/lib/tone';

// The current page's look; a closed group holding it borrows it.
export const SELECTED = 'data-[active=true]:bg-sidebar-accent data-[active=true]:text-sidebar-accent-foreground';

// A neutral lift, which leaves the current page's row alone.
export const HOVER = 'not-data-[active=true]:hover:bg-sidebar-hover not-data-[active=true]:hover:text-foreground';

const ITEM = `flex w-full items-center gap-2 rounded-md text-sidebar-foreground transition-colors ${HOVER} ${SELECTED}`;

const LEVEL = {
  top: 'h-8 px-2 text-sm font-medium',
  // The size of the group row above it.
  kind: 'h-6 pr-2 pl-6 text-[13px]',
};

// A row's counts, right-aligned and tabular so digits line up down the column: the failing, in
// its tone and only above 0, ahead of the total, which keeps the right edge. The icon tells the
// two numbers apart where colour does not show, as in forced colours; the word does it for a
// screen reader, which would otherwise read them run together.
export function RowCounts({ count, failingCount }: NavCounts) {
  if (count === undefined) return null;
  return (
    <span className="ml-auto flex shrink-0 items-center gap-1.5 text-xs tabular-nums">
      {failingCount ? (
        <span className={`flex items-center gap-0.5 ${TONE[VERDICT_TONE.failing].text}`}>
          <CircleAlert className="size-3 shrink-0" aria-hidden />
          {failingCount.toLocaleString()}
          <span className="sr-only"> failing</span>
        </span>
      ) : null}
      <span className="min-w-7 text-right text-muted-foreground">{count.toLocaleString()}</span>
    </span>
  );
}

type NavItemProps = NavCounts & {
  id: DashboardResource;
  label: string;
  level: keyof typeof LEVEL;
  active: boolean;
  icon?: LucideIcon;
};

export function NavItem({ id, label, level, active, icon: Icon, ...counts }: NavItemProps) {
  return (
    <Link
      to="/dashboard"
      search={(prev) => ({ ...prev, resource: id })}
      data-active={active}
      aria-current={active ? 'page' : undefined}
      className={`${ITEM} ${LEVEL[level]}`}
    >
      {Icon && <Icon className="size-4 shrink-0" aria-hidden />}
      {/* A discovered kind's label is the cluster's text. */}
      <span className="truncate">
        <VisibleText text={label} />
      </span>
      <RowCounts {...counts} />
    </Link>
  );
}
