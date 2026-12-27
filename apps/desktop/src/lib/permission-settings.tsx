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

// The permission modes and rules: the one reader of the
// `permissionSettingsStateWatch` and the `permissionRuleList` query, and the six
// mutations over modes and always rules, for the Settings section, and of the
// modes alone for the composer's permission-mode menu, which `PermissionModesProvider`
// holds once per window.
import { createContext, useCallback, useContext, useMemo, useState } from 'react';
import type { ReactNode } from 'react';
import { useMutation, useQuery } from 'urql';
import type { CombinedError } from 'urql';

import { graphql } from '@/gql';
import type {
  PermissionAccessLevel,
  PermissionEffect,
  PermissionMode,
  PermissionPrincipal,
  PermissionRuleInput,
  PermissionModesStateWatchSubscription,
  PermissionSettingsStateWatchSubscription,
  PermissionTarget,
} from '@/gql/graphql';
import { chatGrantsContext } from '@/lib/chat-grants';
import { refusalOf, savedUnread } from '@/lib/graphql/refusal';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';
import { useMutationShowingOwnError } from '@/lib/graphql/use-mutation-showing-own-error';

// The modes alone: the composer needs no rule, and each rule's line costs
// Local-Server a lookup per frame.
const PermissionModesStateWatchDocument = graphql(`
  subscription PermissionModesStateWatch {
    permissionSettingsStateWatch {
      targets {
        target
        defaultMode
        accounts {
          clusterID
          mode
        }
      }
    }
  }
`);

const PermissionSettingsStateWatchDocument = graphql(`
  subscription PermissionSettingsStateWatch {
    permissionSettingsStateWatch {
      targets {
        target
        defaultMode
        accounts {
          account
          name
          clusterID
          mode
          source
        }
      }
      rules {
        id
        effect
        accessLevel
        principal
        target
        scope
        service
        operation
        resource
        line
      }
      alwaysAsks
      accessControl
    }
  }
`);

// The rules drawn while a cluster is picked, whole, so what is drawn is what
// the one answer holds. Which rules can apply is Local-Server's engine's
// answer; never match a rule's pattern here.
const PermissionRuleListDocument = graphql(`
  query PermissionRuleList($clusterID: ClusterID!) {
    permissionRuleList(clusterID: $clusterID) {
      id
      effect
      accessLevel
      principal
      target
      scope
      service
      operation
      resource
      line
    }
  }
`);

const DefaultModeSetMutation = graphql(`
  mutation PermissionDefaultModeSet($target: PermissionTarget!, $mode: PermissionMode!) {
    permissionDefaultModeSet(target: $target, mode: $mode) {
      alwaysAsks
    }
  }
`);

const ModeSetMutation = graphql(`
  mutation PermissionModeSet($target: PermissionTarget!, $account: String!, $mode: PermissionMode!) {
    permissionModeSet(target: $target, account: $account, mode: $mode) {
      alwaysAsks
    }
  }
`);

const ModeClearMutation = graphql(`
  mutation PermissionModeClear($target: PermissionTarget!, $account: String!) {
    permissionModeClear(target: $target, account: $account) {
      alwaysAsks
    }
  }
`);

const RuleAddMutation = graphql(`
  mutation PermissionRuleAdd($input: PermissionRuleInput!) {
    permissionRuleAdd(input: $input) {
      alwaysAsks
    }
  }
`);

const RuleUpdateMutation = graphql(`
  mutation PermissionRuleUpdate($id: String!, $input: PermissionRuleInput!) {
    permissionRuleUpdate(id: $id, input: $input) {
      alwaysAsks
    }
  }
`);

const RuleRemoveMutation = graphql(`
  mutation PermissionRuleRemove($id: String!) {
    permissionRuleRemove(id: $id) {
      alwaysAsks
    }
  }
`);

const RuleRemoveIfUnchangedMutation = graphql(`
  mutation PermissionRuleRemoveIfUnchanged($id: String!, $expected: PermissionRuleInput!) {
    permissionRuleRemove(id: $id, expected: $expected) {
      alwaysAsks
    }
  }
`);

/** An always rule as the user was shown it: its id and what it allows. */
export type ShownRule = { id: string } & Required<PermissionRuleInput>;

/**
 * Removes an always rule for a caller outside Settings, only while it is still the rule
 * the user was shown: an edit since is refused `KUBETAIL_CONFLICT`. A chat's composer
 * lists its rules again, and a refusal reaches FailedWriteNotice.
 */
export function useAlwaysRuleRemove(): (rule: ShownRule) => Promise<unknown> {
  const [, remove] = useMutation(RuleRemoveIfUnchangedMutation);
  return useCallback(
    ({ id, effect, accessLevel, principal, target, scope, service, operation, resource }: ShownRule) =>
      remove(
        { id, expected: { effect, accessLevel, principal, target, scope, service, operation, resource } },
        chatGrantsContext,
      ),
    [remove],
  );
}

// A number for each settings snapshot, in the order they arrive; 0 for none.
const frameNumbers = new WeakMap<object, number>();
let lastFrameNumber = 0;
function frameNumber(settings: object | undefined): number {
  if (settings === undefined) return 0;
  let n = frameNumbers.get(settings);
  if (n === undefined) {
    lastFrameNumber += 1;
    n = lastFrameNumber;
    frameNumbers.set(settings, n);
  }
  return n;
}

export type PermissionSettingsValue = PermissionSettingsStateWatchSubscription['permissionSettingsStateWatch'];

export type TargetModes = PermissionSettingsValue['targets'][number];

export type AccountMode = TargetModes['accounts'][number];

export type Rule = PermissionSettingsValue['rules'][number];

export type RuleInput = {
  effect: PermissionEffect;
  accessLevel: PermissionAccessLevel;
  /** Null is every principal. */
  principal: PermissionPrincipal | null;
  /** Null is every target, which only Deny and Ask may name. */
  target: PermissionTarget | null;
  /** A path pattern whose first segment is the account (permission-pattern.ts). */
  scope: string;
  service: string;
  operation: string;
  resource: string;
};

export type PermissionModes = {
  /** Each target's modes, the last ones held through a reconnect; undefined until Local-Server says. */
  targets: PermissionModesStateWatchSubscription['permissionSettingsStateWatch']['targets'] | undefined;
  /** Whether `targets` is current: while it is not, a change made meanwhile is not in it. */
  live: boolean;
  /** Why the modes could not be read, while they cannot. */
  readError: string | null;
  /** Opens the watch again. */
  retry: () => void;
};

const PermissionModesContext = createContext<PermissionModes | null>(null);

/** Holds the window's one watch of the modes, so a composer that mounts late has them at once. */
export function PermissionModesProvider({ children }: { children: ReactNode }) {
  const { data, phase, error, reopen } = useFoldedSubscription<
    PermissionModesStateWatchSubscription,
    PermissionModesStateWatchSubscription['permissionSettingsStateWatch']
  >(
    { query: PermissionModesStateWatchDocument },
    stateWatchReducer((next) => next.permissionSettingsStateWatch),
  );
  const targets = data?.targets;
  const live = phase === 'live';
  const readError = refusalOf(error);
  const value = useMemo(() => ({ targets, live, readError, retry: reopen }), [targets, live, readError, reopen]);
  return <PermissionModesContext.Provider value={value}>{children}</PermissionModesContext.Provider>;
}

export function usePermissionModes(): PermissionModes {
  const ctx = useContext(PermissionModesContext);
  if (!ctx) throw new Error('usePermissionModes must be used inside <PermissionModesProvider>');
  return ctx;
}

export type PermissionSettings = {
  /**
   * Undefined until Local-Server has answered. While `readingSettings`, the
   * last snapshot, held across a reconnect and a refused read so a form drawn
   * from it keeps its draft.
   */
  settings: PermissionSettingsValue | undefined;
  /**
   * The rules to draw: every rule, or those Local-Server says can apply to the
   * cluster. Undefined until the cluster's list has been read.
   */
  rules: Rule[] | undefined;
  /** Why the rules of the cluster could not be read, while they cannot. */
  ruleListError: string | null;
  /**
   * Whether the cluster's rules are being read, again or for the first time:
   * any `rules` held meanwhile can be older than `settings`.
   */
  readingRules: boolean;
  /** Asks Local-Server for the cluster's rules again. */
  retryRuleList: () => void;
  /** Why the settings could not be read, while they cannot. */
  readError: string | null;
  /**
   * Whether the watch is not live: not yet answered, or reconnecting. Any
   * `settings` held meanwhile can be out of date.
   */
  readingSettings: boolean;
  /** Opens the watch again. */
  retry: () => void;
  /** The last mutation's refusal, until the next mutation. */
  error: string | null;
  setDefaultMode: (target: PermissionTarget, mode: PermissionMode) => void;
  /** Resolves to whether Local-Server took the mode. */
  setMode: (target: PermissionTarget, account: string, mode: PermissionMode) => Promise<boolean>;
  clearMode: (target: PermissionTarget, account: string) => void;
  /** Resolves to whether Local-Server took the rule. */
  addRule: (input: RuleInput) => Promise<boolean>;
  /** Resolves to whether Local-Server took the edit. */
  updateRule: (id: string, input: RuleInput) => Promise<boolean>;
  removeRule: (id: string) => void;
};

/** clusterID, when set, keeps the rules to those that can apply to the cluster. */
export function usePermissionSettings(clusterID: string | null): PermissionSettings {
  // Unshared: the composer and Settings each mount late into the other's stream.
  const {
    data: settings,
    phase,
    error: watchError,
    reopen,
  } = useFoldedSubscription<PermissionSettingsStateWatchSubscription, PermissionSettingsValue>(
    { query: PermissionSettingsStateWatchDocument },
    stateWatchReducer((next) => next.permissionSettingsStateWatch),
    // The form draws a refusal above the settings, and an edit in it outlives both.
    { unshared: true, keepRefused: true },
  );
  // Each frame is a change of the modes, the rules or the clusters, so it
  // asks for the cluster's rules again. A new context runs the query again in
  // the same render, and the list held reads as stale until the answer lands.
  // Keyed on the held snapshot, a reconnect asks once, when its frame lands.
  // It holds the snapshot's number, not the snapshot: urql's cache keeps an
  // answer's context.
  const frame = useMemo(() => ({ frame: frameNumber(settings) }), [settings]);
  const [{ data: listData, error: listError, operation: listOperation, fetching, stale }, reexecuteList] = useQuery({
    query: PermissionRuleListDocument,
    variables: { clusterID: clusterID ?? '' },
    pause: clusterID === null,
    requestPolicy: 'cache-and-network',
    context: frame,
  });
  const readingRules = clusterID !== null && (fetching || stale);
  const retryRuleList = useCallback(() => reexecuteList({ requestPolicy: 'network-only' }), [reexecuteList]);
  const [error, setError] = useState<string | null>(null);
  const [, setDefaultMode] = useMutationShowingOwnError(DefaultModeSetMutation);
  const [, setMode] = useMutationShowingOwnError(ModeSetMutation);
  const [, clearMode] = useMutationShowingOwnError(ModeClearMutation);
  const [, addRule] = useMutationShowingOwnError(RuleAddMutation);
  const [, updateRule] = useMutationShowingOwnError(RuleUpdateMutation);
  const [, removeRule] = useMutationShowingOwnError(RuleRemoveMutation);

  const readError = refusalOf(watchError);
  const readingSettings = phase !== 'live';
  // urql keeps the last answer while the next cluster's is asked, so an answer
  // counts only for the cluster it names.
  const answered = clusterID !== null && listOperation?.variables.clusterID === clusterID;
  const ruleListError = answered ? refusalOf(listError) : null;
  let rules: Rule[] | undefined = settings?.rules;
  if (clusterID !== null) rules = answered && !listError ? listData?.permissionRuleList : undefined;
  return useMemo(() => {
    // The watch brings what a change left. A refusal is drawn until the next
    // mutation; a change that took though its answer could not be read is
    // taken, and says so.
    const run = async (mutation: Promise<{ error?: CombinedError }>) => {
      const answer = await mutation;
      const refusal = refusalOf(answer.error);
      setError(refusal);
      return refusal === null || savedUnread(answer.error);
    };
    return {
      settings,
      rules,
      ruleListError,
      readingRules,
      retryRuleList,
      readError,
      readingSettings,
      retry: reopen,
      error,
      setDefaultMode: (target, mode) => run(setDefaultMode({ target, mode })),
      setMode: (target, account, mode) => run(setMode({ target, account, mode })),
      clearMode: (target, account) => run(clearMode({ target, account })),
      addRule: (input) => run(addRule({ input })),
      updateRule: (id, input) => run(updateRule({ id, input })),
      removeRule: (id) => run(removeRule({ id })),
    };
  }, [
    settings,
    rules,
    ruleListError,
    readingRules,
    retryRuleList,
    readError,
    readingSettings,
    reopen,
    error,
    setDefaultMode,
    setMode,
    clearMode,
    addRule,
    updateRule,
    removeRule,
  ]);
}
