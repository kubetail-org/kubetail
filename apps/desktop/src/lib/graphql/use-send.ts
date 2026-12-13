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

import { useCallback, useMemo, useState } from 'react';
import type { CombinedError } from 'urql';

import { refusalOf } from '@/lib/graphql/refusal';

// A mutation sent from one control: whether a send is in flight, and the last
// refusal until the next send starts.
export type Send<A> = { sending: boolean; error: string | null; run: (arg: A) => Promise<void> };

export function useSend<A>(send: (arg: A) => Promise<{ error?: CombinedError }>): Send<A> {
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const run = useCallback(
    async (arg: A) => {
      setSending(true);
      setError(null);
      try {
        const { error: refused } = await send(arg);
        setError(refusalOf(refused));
      } finally {
        // A send that throws ends too.
        setSending(false);
      }
    },
    [send],
  );
  return useMemo(() => ({ sending, error, run }), [sending, error, run]);
}
