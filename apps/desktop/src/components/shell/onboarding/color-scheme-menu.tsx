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

// The onboarding screen's color scheme: the same preference as Settings' Mode picker,
// behind an icon button that shows the one picked.
import { Button } from '@kubetail/ui/elements/button';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from '@kubetail/ui/elements/dropdown-menu';
import { cn } from '@kubetail/ui/lib/utils';
import { type LucideIcon, Monitor, Moon, Sun } from 'lucide-react';

import { type ColorSchemePreference, useColorScheme } from '@/lib/theme';

const SCHEMES: { value: ColorSchemePreference; label: string; icon: LucideIcon }[] = [
  { value: 'system', label: 'System', icon: Monitor },
  { value: 'light', label: 'Light', icon: Sun },
  { value: 'dark', label: 'Dark', icon: Moon },
];

// `className` restyles the button for the surface it sits on, as the hero's translucent one.
export function ColorSchemeMenu({ className }: { className?: string }) {
  const { preference, setPreference } = useColorScheme();
  const Picked = SCHEMES.find((s) => s.value === preference)!.icon;
  return (
    // Not modal: a modal menu's backdrop would take a drag's press from the band.
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger
        render={<Button type="button" variant="ghost" size="icon" className={cn('text-muted-foreground', className)} />}
        aria-label="Color scheme"
      >
        <Picked className="size-5" aria-hidden />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" sideOffset={4}>
        <DropdownMenuRadioGroup
          value={preference}
          onValueChange={(next) => setPreference(next as ColorSchemePreference)}
        >
          {SCHEMES.map(({ value, label, icon: Icon }) => (
            <DropdownMenuRadioItem key={value} value={value}>
              <Icon className="size-4" aria-hidden />
              {label}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
