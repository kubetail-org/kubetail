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

// The webview's client for the desktop settings, the host-persisted settings file and its
// source of truth (`src-tauri/src/desktop_settings.rs`). Owns the whole protocol — boot
// injection (`readInjectedDesktopSettings`), patch writes (`updateDesktopSettings`), and the
// post-write broadcast with its catch-up read (`subscribeDesktopSettings`) — so a setting's module only picks its
// field out. Adding a setting means adding a field here and in the host, not a new
// command or sync path. See docs/adr/2026-08-09-host-json-settings.md
import { invoke } from '@tauri-apps/api/core';
import { listen } from '@tauri-apps/api/event';

// The settings file as the host serializes it. Every setting optional; values are typed
// `string` (not narrow unions) because the file is external input — each setting's
// module validates its own field, so a newer host format can't break an older webview.
export type DesktopSettings = {
  schemaVersion?: number;
  colorSchemePreference?: string;
  // Set once the first-launch onboarding is finished or skipped.
  onboardingCompleted?: boolean;
};

// Only present fields are written; the host merges. Mirrors the host's `DesktopSettingsPatch`.
export type DesktopSettingsPatch = Partial<Omit<DesktopSettings, 'schemaVersion'>>;

declare global {
  interface Window {
    __KUBETAIL_DESKTOP_SETTINGS__?: DesktopSettings;
  }
}

// Hand-mirrors `desktop_settings::UPDATED_EVENT`; carries the merged file.
const UPDATED_EVENT = 'desktop-settings-updated';

// The host-injected file, as of the last write before this load; empty outside
// Tauri (plain-browser dev). Synchronous — safe during first paint.
export function readInjectedDesktopSettings(): DesktopSettings {
  return window.__KUBETAIL_DESKTOP_SETTINGS__ ?? {};
}

// Callers apply optimistically; a failed write costs durability across restart,
// not the current session. Resolves to whether the write landed, and never rejects.
export function updateDesktopSettings(patch: DesktopSettingsPatch): Promise<boolean> {
  return invoke('update_desktop_settings', { patch }).then(
    () => true,
    () => false,
  );
}

// The settings file as the host reads it now. Rejects when the host cannot be asked.
export function readDesktopSettings(): Promise<DesktopSettings> {
  return invoke<DesktopSettings>('read_desktop_settings').then((file) => file ?? {});
}

// Subscribe to the host's post-write broadcast. The returned unsubscribe is safe
// to call before `listen` resolves — a `useEffect` cleanup never awaits registration.
//
// A write that landed while this page was loading was broadcast to no listener,
// so once listening, read the file once. A broadcast heard first is newer.
export function subscribeDesktopSettings(onUpdate: (file: DesktopSettings) => void): () => void {
  let unlisten: (() => void) | undefined;
  let cancelled = false;
  let heard = false;

  listen<DesktopSettings>(UPDATED_EVENT, (event) => {
    heard = true;
    onUpdate(event.payload ?? {});
  })
    .then((fn) => {
      // Unsubscribed while `listen` was still in flight.
      if (cancelled) {
        fn();
        return undefined;
      }
      unlisten = fn;
      return readDesktopSettings().then((file) => {
        if (!cancelled && !heard) onUpdate(file);
      });
    })
    // Absent bridge (plain-browser dev) — no settings to track.
    .catch(() => {});

  return () => {
    cancelled = true;
    unlisten?.();
  };
}
