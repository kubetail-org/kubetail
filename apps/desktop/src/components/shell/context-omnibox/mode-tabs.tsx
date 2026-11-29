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

// The omnibox's Chat/Dashboard tabs: a muted track holding two icon tabs, each named in its
// tooltip. The active one is a wide white pill; the inactive one a faded 28px circle flush
// against it, so the pill reads as the switch's position. Router links, not local state, so
// each mode is a real deep-linkable route; the active one is styled off the router's
// `data-status`.
import { Tooltip, TooltipContent, TooltipTrigger } from '@kubetail/ui/elements/tooltip';
import { cn } from '@kubetail/ui/lib/utils';
import { Link } from '@tanstack/react-router';
import { LayoutDashboard, MessageCircle } from 'lucide-react';
import type { LucideIcon } from 'lucide-react';

import { APP_BAR_TRACK_CLASS } from '@/lib/control-style';

const TAB_CLASS = cn(
  'flex size-7 items-center justify-center rounded-full',
  'text-foreground/50 hover:text-foreground',
  'transition-[width,background-color,color,box-shadow] duration-200 ease-[cubic-bezier(0.22,1,0.36,1)] motion-reduce:transition-none',
  'data-[status=active]:w-10 data-[status=active]:bg-segment-active data-[status=active]:text-foreground data-[status=active]:shadow-pill',
);

function Tab({
  to,
  label,
  icon: Icon,
  className,
}: {
  to: '/chat' | '/dashboard';
  label: string;
  icon: LucideIcon;
  className?: string;
}) {
  return (
    <Tooltip>
      <TooltipTrigger render={<Link to={to} aria-label={label} className={cn(TAB_CLASS, className)} />}>
        <Icon className="size-4" aria-hidden />
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  );
}

// The omnibox lays the track out and gives it its hit area.
export function ModeTabs({ className }: { className?: string }) {
  return (
    <nav aria-label="View" className={cn(APP_BAR_TRACK_CLASS, 'gap-0 bg-muted', className)}>
      {/* The speech bubble's tail weighs it down; lifting it half a pixel centres it by eye. */}
      <Tab to="/chat" label="Chat" icon={MessageCircle} className="pb-px" />
      <Tab to="/dashboard" label="Dashboard" icon={LayoutDashboard} />
    </nav>
  );
}
