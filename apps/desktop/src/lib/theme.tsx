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

// Theming controller, two orthogonal axes: (1) color scheme — a
// `ColorSchemePreference` (`system`/`light`/`dark`) resolved to a `ColorScheme`
// that toggles the `.dark` class Tailwind keys on; (2) theme (skin) — the named
// palette within a scheme, not built yet ("theme" is reserved for it;
// `resolveColorScheme` is the seam). The preference's source of truth is the host's
// desktop settings (see `lib/desktop-settings.ts`); the `index.html` inline script hand-mirrors
// `resolveColorScheme` for first paint.
// See docs/adr/2026-08-09-first-paint-theming.md
import type { ReactNode } from 'react';
import { createContext, useContext, useEffect, useMemo, useRef, useState } from 'react';

import { readInjectedDesktopSettings, subscribeDesktopSettings, updateDesktopSettings } from '@/lib/desktop-settings';
import { reportHostActionError } from '@/lib/error-bus';

// The user's choice (includes "system"); resolves to a concrete `ColorScheme`.
export type ColorSchemePreference = 'system' | 'light' | 'dark';
// The resolved color scheme actually painted.
export type ColorScheme = 'light' | 'dark';

const DEFAULT_PREFERENCE: ColorSchemePreference = 'system';

function isColorSchemePreference(value: unknown): value is ColorSchemePreference {
  return value === 'system' || value === 'light' || value === 'dark';
}

// Preference from the injected settings snapshot; defaults to "system" when
// absent, unset, or unrecognized.
export function readInjectedPreference(): ColorSchemePreference {
  const value = readInjectedDesktopSettings().colorSchemePreference;
  return isColorSchemePreference(value) ? value : DEFAULT_PREFERENCE;
}

function systemPrefersDark(): boolean {
  return window.matchMedia('(prefers-color-scheme: dark)').matches;
}

// "system" defers to the OS. The seam for the future skin axis.
export function resolveColorScheme(preference: ColorSchemePreference): ColorScheme {
  if (preference === 'system') return systemPrefersDark() ? 'dark' : 'light';
  return preference;
}

// Mirror the resolved scheme onto `<html>` as `.dark`. When the skin axis lands,
// this also sets `data-theme`.
export function applyPreference(preference: ColorSchemePreference): void {
  document.documentElement.classList.toggle('dark', resolveColorScheme(preference) === 'dark');
}

// `saved` is the host's file as last heard; `pending` is this window's choice
// until the host saves or refuses it. A window shows `pending ?? saved`. It
// relies on the host's broadcasts for order: a broadcast the host fails to send
// can leave a window, this one included, off the file until the next.
type SchemeState = {
  saved: ColorSchemePreference;
  pending: ColorSchemePreference | null;
};

type ThemeContextValue = {
  preference: ColorSchemePreference;
  setPreference: (preference: ColorSchemePreference) => void;
};

const ThemeContext = createContext<ThemeContextValue | null>(null);

// Owns the color-scheme preference; the future skin selection lands here too
// (hence the "Theme" umbrella name).
export function ThemeProvider({ children }: { children: ReactNode }) {
  const [scheme, setScheme] = useState<SchemeState>(() => ({ saved: readInjectedPreference(), pending: null }));
  const preference = scheme.pending ?? scheme.saved;
  // Each local choice's number, so only the latest one's write settles `pending`.
  const latestChoice = useRef(0);

  // Re-apply on preference change and, while "system", on OS scheme flips; an
  // explicit Light/Dark choice ignores the OS entirely.
  useEffect(() => {
    applyPreference(preference);
    if (preference !== 'system') return undefined;
    const mql = window.matchMedia('(prefers-color-scheme: dark)');
    const onChange = () => applyPreference('system');
    mql.addEventListener('change', onChange);
    return () => mql.removeEventListener('change', onChange);
  }, [preference]);

  // Track the host's post-write broadcast so any window's change lands here. A
  // broadcast settles `pending` only when it carries it: an earlier write's, or
  // the late catch-up read, must not undo a newer choice. An unrecognized value
  // is ignored, not reset — a newer host format can't yank the scheme out from
  // under us.
  useEffect(
    () =>
      subscribeDesktopSettings((file) => {
        const value = file.colorSchemePreference;
        if (!isColorSchemePreference(value)) return;
        setScheme((s) => ({ saved: value, pending: s.pending === value ? null : s.pending }));
      }),
    [],
  );

  const value = useMemo<ThemeContextValue>(
    () => ({
      preference,
      setPreference: (next) => {
        // Optimistic: apply locally now, persist in the background. The host
        // fails the write only when the file is unchanged, so a refused choice
        // falls back to `saved`.
        const choice = ++latestChoice.current;
        setScheme((s) => ({ ...s, pending: next }));
        void updateDesktopSettings({ colorSchemePreference: next }).then((landed) => {
          if (!landed) reportHostActionError(new Error('desktop settings: write: colorSchemePreference'));
          if (choice !== latestChoice.current) return;
          setScheme((s) => {
            if (s.pending !== next) return s;
            return landed ? { saved: next, pending: null } : { ...s, pending: null };
          });
        });
      },
    }),
    [preference],
  );

  return <ThemeContext.Provider value={value}>{children}</ThemeContext.Provider>;
}

// Named for the scheme axis, leaving room for a future `useTheme`/skin hook.
export function useColorScheme(): ThemeContextValue {
  const ctx = useContext(ThemeContext);
  if (!ctx) throw new Error('useColorScheme must be used within a ThemeProvider');
  return ctx;
}
