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

import DarkIcon from '@/assets/icons/mark-dark.svg?react';
import LightIcon from '@/assets/icons/mark-light.svg?react';

const SIZE_CLASS = {
  24: 'size-6',
  48: 'size-12',
  52: 'size-13',
  80: 'size-20',
  96: 'size-24',
  520: 'size-130',
} as const;

// The app's mark: a heptagon in light or dark, following the colour scheme. Its
// masters are its own: the OS app icon is a rounded square. Inline SVG, so it
// draws with the DOM it sits in. Decorative, so whatever draws it says the name
// itself. index.html carries a static copy for the frames before React mounts;
// that copy cannot import this, so it restates the 80px shape ReadyGate draws.
// The svgs carry width/height as well as classes: the SVG files are 1024px, and
// in dev a frame can draw before index.css applies.
export function AppMark({ size }: { size: keyof typeof SIZE_CLASS }) {
  return (
    <span aria-hidden data-testid="app-mark" className={`${SIZE_CLASS[size]} shrink-0`}>
      <LightIcon width={size} height={size} className="size-full dark:hidden" />
      <DarkIcon width={size} height={size} className="hidden size-full dark:block" />
    </span>
  );
}
