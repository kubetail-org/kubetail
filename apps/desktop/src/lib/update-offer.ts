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

// The update the host offers, and the version the user dismissed. The host checks,
// verifies and names the version; the update notice draws it, and its buttons call
// host commands that take no argument.
// See docs/adr/2026-12-11-the-host-checks-for-updates-on-every-platform-and-the-webview-shows-its-offer.md
import { Channel, invoke } from '@tauri-apps/api/core';
import { useCallback, useEffect, useState, useSyncExternalStore } from 'react';

import { reportHostActionError, reportHostError } from '@/lib/error-bus';
import { storageKey } from '@/lib/storage-key';

/** What the notice's button does: install in the app, or open the release's page. */
export type UpdateAction = 'Install' | 'Download';

/** A final newer than the app, from a manifest the host verified. */
export type UpdateOffer = { version: string; action: UpdateAction };

// The host offers finals alone. A frame naming anything else is drawn as no offer.
// Its numbers are the host's: SemVer's, with no leading zero, each within a u64.
const FINAL_VERSION = /^(0|[1-9]\d{0,19})\.(0|[1-9]\d{0,19})\.(0|[1-9]\d{0,19})$/;
const U64_MAX = 2n ** 64n - 1n;

/** A host frame as an offer, or null for none or for one this build cannot draw. */
export function readOffer(frame: unknown): UpdateOffer | null {
  if (typeof frame !== 'object' || frame === null) return null;
  const { version, action } = frame as Record<string, unknown>;
  if (typeof version !== 'string' || !FINAL_VERSION.test(version)) return null;
  if (!version.split('.').every((part) => BigInt(part) <= U64_MAX)) return null;
  if (action !== 'Install' && action !== 'Download') return null;
  return { version, action };
}

/** The host's offer, kept current; null for none, undefined until its first frame. */
export function useUpdateOffer(): UpdateOffer | null | undefined {
  const [offer, setOffer] = useState<UpdateOffer | null>();
  useEffect(() => {
    let active = true;
    const channel = new Channel<unknown>((frame) => {
      if (active) setOffer(readOffer(frame));
    });
    invoke('update_offer_state_watch', { channel }).catch(reportHostError);
    return () => {
      active = false;
    };
  }, []);
  return offer;
}

// A key per dismissed version, so a dismiss is one write that no other window's can undo.
const DISMISSED_PREFIX = storageKey('update-dismissed-');
const dismissedKey = (version: string) => `${DISMISSED_PREFIX}${version}`;

// This window's subscribers: `storage` fires in every window but the one that wrote.
const dismissListeners = new Set<() => void>();

function subscribeDismissed(onChange: () => void): () => void {
  // A null key is a cleared store.
  const onStorage = (event: StorageEvent) => {
    if (event.key === null || event.key.startsWith(DISMISSED_PREFIX)) onChange();
  };
  dismissListeners.add(onChange);
  window.addEventListener('storage', onStorage);
  return () => {
    dismissListeners.delete(onChange);
    window.removeEventListener('storage', onStorage);
  };
}

/**
 * The offer to show, and its dismiss: the host's offer unless the user dismissed its
 * version. A dismiss holds for good, in every window, and hides that version alone.
 */
export function useShownUpdateOffer(): [UpdateOffer | null, () => void] {
  const offer = useUpdateOffer();
  const version = offer?.version;
  // Reads the key again once subscribed, so a dismiss made while this window loads is kept.
  const dismissed = useSyncExternalStore(
    subscribeDismissed,
    () => version !== undefined && localStorage.getItem(dismissedKey(version)) !== null,
  );
  // The version dismissed in this window, which hides it when the store takes no write.
  const [dismissedHere, setDismissedHere] = useState<string>();
  const dismiss = useCallback(() => {
    if (version === undefined) return;
    setDismissedHere(version);
    try {
      localStorage.setItem(dismissedKey(version), '');
    } catch {
      // A full store: the dismiss holds in this window until it reloads.
      return;
    }
    dismissListeners.forEach((onChange) => onChange());
  }, [version]);
  const shown = offer && !dismissed && offer.version !== dismissedHere ? offer : null;
  return [shown, dismiss];
}

/** Runs the tray's install of the update on offer, which restarts the app. */
export function installUpdate(): void {
  invoke('install_update').catch(reportHostActionError);
}

/** Opens the page of the release on offer in the system browser. */
export function openReleasePage(): void {
  invoke('open_release_page').catch(reportHostActionError);
}
