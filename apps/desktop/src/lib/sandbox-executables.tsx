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

// The executables the sandbox probe checks, as the last probe found each, and the
// user's three changes: Probe again, register and remove. The one reader of
// the watch and the mutations. A probe can outlast a request, so the mutation
// asks for one and answers at once, and the watch carries its end — a fresh
// value on each start, each end and each change to the registered executables,
// from every window, so nothing is asked again.
import { useCallback, useEffect, useRef, useState } from 'react';

import { graphql } from '@/gql';
import type { SandboxExecutablesStateWatchSubscription } from '@/gql/graphql';
import { refusalOf, savedUnread } from '@/lib/graphql/refusal';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import { useMutationShowingOwnError } from '@/lib/graphql/use-mutation-showing-own-error';

const SandboxExecutablesStateWatchDocument = graphql(`
  subscription SandboxExecutablesStateWatch {
    sandboxExecutablesStateWatch {
      probing
      probes
      executables {
        name
        invocation
        registered
        probed
        resolved
        shim
        target
        ok
        version
        error
        refusal
      }
    }
  }
`);

const SandboxExecutablesProbeMutation = graphql(`
  mutation SandboxExecutablesProbe {
    sandboxExecutablesProbe {
      name
    }
  }
`);

const SandboxExecutableRegisterMutation = graphql(`
  mutation SandboxExecutableRegister($name: String!, $invocation: String) {
    sandboxExecutableRegister(name: $name, invocation: $invocation) {
      name
    }
  }
`);

const SandboxExecutableRemoveMutation = graphql(`
  mutation SandboxExecutableRemove($name: String!) {
    sandboxExecutableRemove(name: $name) {
      name
    }
  }
`);

type SandboxExecutablesReport = SandboxExecutablesStateWatchSubscription['sandboxExecutablesStateWatch'];
export type SandboxExecutable = SandboxExecutablesReport['executables'][number];

// A state watch: the last frame is the whole state.
const lastReport = stateWatchReducer(
  (data: SandboxExecutablesStateWatchSubscription) => data.sandboxExecutablesStateWatch,
);

export type SandboxExecutables = {
  /** Every executable the probe checks, as the last probe found each; undefined until Local-Server has answered. */
  report: SandboxExecutable[] | undefined;
  /** Whether `report` is current, not held through a reconnect: a probe or a remove acts on it only then. */
  live: boolean;
  /** A probe runs, or has been asked for and not yet started. */
  probing: boolean;
  /** A register or a remove is in flight. */
  changing: boolean;
  /** Each mutation's last refusal, until it runs again. */
  probeError: string | null;
  registerError: string | null;
  removeError: string | null;
  /** Asks for a probe; held as `probing` only when pressed over a live report, which it counts from. */
  probe: () => Promise<void>;
  /** Registers name with invocation, or `<name> --version` when it is empty; true once it is taken, even when its answer could not be read. */
  register: (name: string, invocation: string) => Promise<boolean>;
  remove: (name: string) => Promise<void>;
};

export function useSandboxExecutables(): SandboxExecutables {
  const { data, phase, generation } = useFoldedSubscription(
    { query: SandboxExecutablesStateWatchDocument },
    lastReport,
  );
  const [, probeMutation] = useMutationShowingOwnError(SandboxExecutablesProbeMutation);
  const [, registerMutation] = useMutationShowingOwnError(SandboxExecutableRegisterMutation);
  const [, removeMutation] = useMutationShowingOwnError(SandboxExecutableRemoveMutation);
  // The watch can fold a short probe's start into its end, so a press is held
  // down by the count of probes, not by `probing`. The mutation answers at once,
  // before its probe starts when one runs, so the press waits for a live report
  // that counts past its baseline, or that comes on a newer connection (a
  // reconnect, or a restarted Local-Server that counts from zero). From there
  // the report's own `probing` drives the indicator: a probe queued behind
  // another starts in the frame that ends it, so `probing` stays true between.
  const [press, setPress] = useState<{ id: number; baseline: number; answeredAt?: number } | null>(null);
  const pressSeq = useRef(0);
  const probes = phase === 'live' ? data?.probes : undefined;
  // What a press reads when it is made and when it is answered, not when its
  // callback was made: an import calls a `probe` from before its refresh.
  const latest = useRef({ probes, generation });
  useEffect(() => {
    latest.current = { probes, generation };
  });
  const released =
    press?.answeredAt !== undefined &&
    probes !== undefined &&
    (probes > press.baseline || generation !== press.answeredAt);
  // Once released, a later reconnect must not hold the button again.
  if (released) setPress(null);
  const [changing, setChanging] = useState(false);
  const [probeError, setProbeError] = useState<string | null>(null);
  const [registerError, setRegisterError] = useState<string | null>(null);
  const [removeError, setRemoveError] = useState<string | null>(null);

  const probe = useCallback(async () => {
    // Without a live report (an import's probe; the button waits for one) nothing
    // is held, and the report's own `probing` drives the indicator.
    const id = ++pressSeq.current;
    const baseline = latest.current.probes;
    setPress(baseline === undefined ? null : { id, baseline });
    const { error } = await probeMutation({});
    // A newer press owns the button and the message.
    if (pressSeq.current !== id) return;
    setPress(error || baseline === undefined ? null : { id, baseline, answeredAt: latest.current.generation });
    setProbeError(refusalOf(error));
  }, [probeMutation]);

  const register = useCallback(
    async (name: string, invocation: string) => {
      setChanging(true);
      const { error } = await registerMutation({ name, invocation: invocation === '' ? null : invocation });
      setChanging(false);
      setRegisterError(refusalOf(error));
      // A register that took though its answer could not be read is taken.
      return !error || savedUnread(error);
    },
    [registerMutation],
  );

  const remove = useCallback(
    async (name: string) => {
      setChanging(true);
      const { error } = await removeMutation({ name });
      setChanging(false);
      setRemoveError(refusalOf(error));
    },
    [removeMutation],
  );

  return {
    report: data?.executables,
    live: phase === 'live',
    probing: (press !== null && !released) || (data?.probing ?? false),
    changing,
    probeError,
    registerError,
    removeError,
    probe,
    register,
    remove,
  };
}
