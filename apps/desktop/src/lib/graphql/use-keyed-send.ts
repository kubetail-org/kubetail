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

import { useCallback, useRef, useState } from 'react';
import type { CombinedError } from 'urql';

import { refusalOf } from '@/lib/graphql/refusal';

// A mutation sent per key, one in flight per key, and each key's last refusal
// until its next send.
export type KeyedSend<A extends unknown[]> = {
  pending: ReadonlySet<string>;
  errors: ReadonlyMap<string, string>;
  run: (key: string, ...args: A) => Promise<void>;
};

export function useKeyedSend<A extends unknown[]>(
  send: (key: string, ...args: A) => Promise<{ error?: CombinedError }>,
): KeyedSend<A> {
  const [pending, setPending] = useState<ReadonlySet<string>>(new Set());
  const [errors, setErrors] = useState<ReadonlyMap<string, string>>(new Map());
  // Read synchronously: two presses inside one render both see the same `pending`.
  const inFlight = useRef(new Set<string>());

  const run = useCallback(
    async (key: string, ...args: A) => {
      if (inFlight.current.has(key)) return;
      inFlight.current.add(key);
      setPending(new Set(inFlight.current));
      setErrors((prev) => {
        if (!prev.has(key)) return prev;
        const next = new Map(prev);
        next.delete(key);
        return next;
      });
      try {
        const { error } = await send(key, ...args);
        const refusal = refusalOf(error);
        if (refusal) setErrors((prev) => new Map(prev).set(key, refusal));
      } finally {
        // A send that throws frees its key too.
        inFlight.current.delete(key);
        setPending(new Set(inFlight.current));
      }
    },
    [send],
  );

  return { pending, errors, run };
}
