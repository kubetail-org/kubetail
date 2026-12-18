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

import { CombinedError } from 'urql';

// Per-operation transport-status registry (keyed by urql `operation.key`), from
// subscribe-exchange to useFoldedSubscription. `generation` is a process-wide
// monotonic serial stamped per successful open — global, not per-key, because
// urql retains accumulators across variable changes and pause/re-execute, where
// a per-key counter could alias a carried-over tag.
// See docs/adr/2026-08-09-transport-status-generation.md
//
// `error` is why the subscription is failing, and each half has its own life.
// Local-Server's reason (`graphQLErrors`) is held through the reconnect's `open` and
// cleared only by a healthy frame: a subscription the server kills on every subscribe
// opens each time. A transport's (`networkError`) is cleared by the `open` that ends
// the outage. A retry that cannot dial carries both.
//
// `failedGeneration` is the generation the server last ended the subscription under, 0
// before any. The connection in hand has failed while it equals `generation`.
export type TransportStatus = {
  connected: boolean;
  generation: number;
  failedGeneration: number;
  error: CombinedError | undefined;
};

// Shared frozen default: useSyncExternalStore's getSnapshot must return a
// referentially stable object or it re-renders forever.
const DEFAULT: TransportStatus = Object.freeze({
  connected: false,
  generation: 0,
  failedGeneration: 0,
  error: undefined,
});

type Entry = {
  // Replaced, not mutated — identity tracks change for useSyncExternalStore.
  snapshot: TransportStatus;
  listeners: Set<() => void>;
};

const registry = new Map<number, Entry>();

function entryFor(key: number): Entry {
  let entry = registry.get(key);
  if (!entry) {
    entry = { snapshot: DEFAULT, listeners: new Set() };
    registry.set(key, entry);
  }
  return entry;
}

function set(key: number, next: TransportStatus) {
  const entry = entryFor(key);
  // No-op on no change: repeated markDisconnected (each failed dial) mustn't
  // churn snapshots and re-render.
  const prev = entry.snapshot;
  // Errors compare by message: each retry that dies of the same reason brings a new one.
  if (
    prev.connected === next.connected &&
    prev.generation === next.generation &&
    prev.failedGeneration === next.failedGeneration &&
    prev.error?.message === next.error?.message
  ) {
    return;
  }
  entry.snapshot = next;
  entry.listeners.forEach((cb) => cb());
}

export function getStatus(key: number): TransportStatus {
  return registry.get(key)?.snapshot ?? DEFAULT;
}

// Change listener for useSyncExternalStore; safe before the key is ever marked.
export function subscribeStatus(key: number, cb: () => void): () => void {
  const entry = entryFor(key);
  entry.listeners.add(cb);
  return () => {
    entry.listeners.delete(cb);
    // Whichever teardown removes the final listener owns reclamation —
    // `clearStatus` can run before the store listener detaches, so without
    // this the registry grows one entry per distinct op key.
    if (entry.listeners.size === 0) registry.delete(key);
  };
}

let connectionSerial = 0;

// Fresh globally-unique generation — the hook's reset trigger.
export function markConnected(key: number) {
  connectionSerial += 1;
  const { error, failedGeneration } = getStatus(key);
  set(key, {
    connected: true,
    generation: connectionSerial,
    failedGeneration,
    error: error?.networkError ? serverError(error) : error,
  });
}

// Keep the generation: a drop isn't a new connection, so the hook keeps
// last-known data through the outage.
export function markDisconnected(key: number) {
  set(key, { ...getStatus(key), connected: false });
}

// The server's half of `error`, alone.
function serverError({ graphQLErrors }: CombinedError): CombinedError | undefined {
  return graphQLErrors.length > 0 ? new CombinedError({ graphQLErrors }) : undefined;
}

// A drop with the server's reason. The transport delivered it, so no outage stands.
export function markFailed(key: number, error: CombinedError) {
  const prev = getStatus(key);
  set(key, { ...prev, connected: false, failedGeneration: prev.generation, error });
}

// A drop the transport caused. The server's reason, if one stands, stays beside it.
export function markUnreachable(key: number, networkError: Error) {
  const prev = getStatus(key);
  const error = new CombinedError({ networkError, graphQLErrors: prev.error?.graphQLErrors });
  set(key, { ...prev, connected: false, error });
}

// A healthy frame: the subscription works again.
export function clearError(key: number) {
  set(key, { ...getStatus(key), error: undefined });
}

// Consumer teardown: drop the entry, or if a straggler consumer is still
// mounted, reset it to disconnected (via `set`, reusing notify + change-guard).
export function clearStatus(key: number) {
  const entry = registry.get(key);
  if (!entry) return;
  if (entry.listeners.size === 0) registry.delete(key);
  else set(key, DEFAULT);
}
