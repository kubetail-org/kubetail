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

// The brand menu standing in for the menu bar on the frameless platforms. `AppBar`
// mounts it only off macOS, which keeps its native global menu (`src-tauri/app_menu.rs`).
// Registers the app-wide shortcuts while mounted, since with no native menu nothing
// else does.
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
  DropdownMenuTrigger,
} from '@kubetail/ui/elements/dropdown-menu';
import { ChevronDown } from 'lucide-react';

import { AppMark } from '@/components/primitives/app-mark';
import { newWindow, quit, useAppShortcuts } from '@/lib/app-shortcuts';

export function AppMenu() {
  useAppShortcuts();

  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        aria-label="Application menu"
        className="flex h-8 items-center gap-1 rounded-md px-1.5 outline-none hover:bg-app-bar-hover focus-visible:ring-2 focus-visible:ring-ring"
      >
        <AppMark size={24} />
        <ChevronDown className="size-3.5 text-muted-foreground" aria-hidden />
      </DropdownMenuTrigger>
      <DropdownMenuContent align="start" sideOffset={4} className="min-w-48">
        <DropdownMenuItem onClick={newWindow}>
          New Window
          <DropdownMenuShortcut>Ctrl+N</DropdownMenuShortcut>
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <DropdownMenuItem onClick={quit}>
          Quit
          <DropdownMenuShortcut>Ctrl+Q</DropdownMenuShortcut>
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
