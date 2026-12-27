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

// The looks controls share across areas that do not import each other.

// The app bar's controls share the `APP_BAR_*` classes with components the bar imports: the
// omnibox and the window's caption buttons. They sit outside `app-bar/`, so neither has to
// import the folder that imports it.

// Hover and press are washes over the bar's own tint rather than the library's fixed `bg-muted`.
// The `dark:` form is needed too: `ghost` carries its own `dark:hover:bg-muted/50`, which
// tailwind-merge only replaces with a class in the same variant chain.
export const APP_BAR_HOVER_CLASS =
  'hover:bg-app-bar-hover dark:hover:bg-app-bar-hover active:bg-app-bar-pressed dark:active:bg-app-bar-pressed';

// The round 32px shape that groups related controls in the app bar. It carries no fill and
// no gap: a capsule is raised above the bar, the mode tabs' track is sunk into it.
export const APP_BAR_TRACK_CLASS = 'flex h-8 items-center rounded-full p-0.5';

// The outline and shadow of what is raised above the bar, the omnibox and the capsules: on
// the light bar a fill alone is too close to the bar's to read. The outline is an inset ring,
// which takes no room, so the omnibox's hit areas reach its edge.
export const APP_BAR_RAISED_CLASS = 'inset-ring inset-ring-app-bar-control-border shadow-xs';

// A raised group of app-bar buttons.
export const APP_BAR_CAPSULE_CLASS = `${APP_BAR_TRACK_CLASS} ${APP_BAR_RAISED_CLASS} gap-0.5 bg-app-bar-capsule`;

// The look of the controls at the top of the left sidebar: New chat and both search
// boxes. The fill and the border are the chat composer's, so they stay opaque on the
// sidebar's tint in both themes.
//
// The `dark:` border is needed too: the outline button carries `dark:border-input`,
// which tailwind-merge only replaces with a class in the same variant chain.
export const SIDEBAR_CONTROL_CLASS = 'rounded-lg border-border bg-background shadow-xs dark:border-border dark:bg-card';

// The stroke of a 12px Lucide icon in an `icon-xs` button. Lucide measures it in
// its 24-unit viewBox, so 2.2 draws the design's 1.1px line.
export const SMALL_ICON_STROKE = 2.2;

// A pressable row in a list of records: the Incidents dialog's.
export const LIST_ROW_CLASS =
  'flex w-full flex-col rounded-md px-2 py-1.5 text-left text-sm outline-none hover:bg-accent/50 focus-visible:ring-[3px] focus-visible:ring-ring/50';

// A chip on a running task's card in the chat's context panel: a ghost `xs` button's own
// classes. The sandbox and mode popovers draw their triggers as one there.
export const CARD_CHIP_CLASS = 'gap-1 bg-secondary px-1.5 font-normal text-secondary-foreground';
