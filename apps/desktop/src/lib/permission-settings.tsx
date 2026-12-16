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

// The permission modes and rules: the one reader of the `permissionSettingsGet`
// and `permissionRuleList` queries and the six mutations over modes and always
// rules, for the Settings section and the composer's permission-mode menu.
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useMutation, useQuery } from 'urql';
import type { CombinedError } from 'urql';

import { graphql } from '@/gql';
import type {
  PermissionAccessLevel,
  PermissionEffect,
  PermissionMode,
  PermissionPrincipal,
  PermissionSettingsGetQuery,
  PermissionTarget,
} from '@/gql/graphql';
import { refusalOf, savedUnread } from '@/lib/graphql/refusal';

const PermissionSettingsGetDocument = graphql(`
  query PermissionSettingsGet {
    permissionSettingsGet {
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

// Fired when a permission mutation's answer lands. Every mounted hook hears
// it, a pane opened while the mutation was out included, and reads again what
// it shows.
const permissionsChanged = new EventTarget();

export type PermissionSettingsValue = PermissionSettingsGetQuery['permissionSettingsGet'];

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

export type PermissionSettings = {
  /** Undefined until Local-Server has answered. */
  settings: PermissionSettingsValue | undefined;
  /**
   * The rules to draw: every rule, or those Local-Server says can apply to the
   * cluster. Undefined until the cluster's list has been read.
   */
  rules: Rule[] | undefined;
  /** Why the rules of the cluster could not be read, while they cannot. */
  ruleListError: string | null;
  /** Why the settings could not be read, while they cannot. */
  readError: string | null;
  /** Whether the settings are being read, again or for the first time. */
  readingSettings: boolean;
  /** Asks Local-Server for the settings again. */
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
  // Asked again on every opening and whenever the window regains focus: another
  // window can change the settings, and the clusters watch can learn a cluster,
  // and neither reaches this window's cache.
  const [{ data, error: queryError, fetching: readingSettings }, reexecute] = useQuery({
    query: PermissionSettingsGetDocument,
    requestPolicy: 'cache-and-network',
  });
  const [{ data: listData, error: listError, operation: listOperation }, reexecuteList] = useQuery({
    query: PermissionRuleListDocument,
    variables: { clusterID: clusterID ?? '' },
    pause: clusterID === null,
    requestPolicy: 'cache-and-network',
  });
  const refresh = useCallback(() => {
    reexecute({ requestPolicy: 'network-only' });
    if (clusterID !== null) reexecuteList({ requestPolicy: 'network-only' });
  }, [reexecute, clusterID, reexecuteList]);
  useEffect(() => {
    window.addEventListener('focus', refresh);
    return () => window.removeEventListener('focus', refresh);
  }, [refresh]);
  useEffect(() => {
    permissionsChanged.addEventListener('change', refresh);
    return () => permissionsChanged.removeEventListener('change', refresh);
  }, [refresh]);
  // Every rule, drawn again, can be older than the cluster's list just shown.
  const shownCluster = useRef(clusterID);
  useEffect(() => {
    if (shownCluster.current === clusterID) return;
    shownCluster.current = clusterID;
    if (clusterID === null) reexecute({ requestPolicy: 'network-only' });
  }, [clusterID, reexecute]);
  const [error, setError] = useState<string | null>(null);
  const [, setDefaultMode] = useMutation(DefaultModeSetMutation);
  const [, setMode] = useMutation(ModeSetMutation);
  const [, clearMode] = useMutation(ModeClearMutation);
  const [, addRule] = useMutation(RuleAddMutation);
  const [, updateRule] = useMutation(RuleUpdateMutation);
  const [, removeRule] = useMutation(RuleRemoveMutation);

  const settings = data?.permissionSettingsGet;
  const readError = refusalOf(queryError);
  // urql keeps the last answer while the next cluster's is asked, so an answer
  // counts only for the cluster it names.
  const answered = clusterID !== null && listOperation?.variables.clusterID === clusterID;
  const ruleListError = answered ? refusalOf(listError) : null;
  let rules: Rule[] | undefined = settings?.rules;
  if (clusterID !== null) rules = answered && !listError ? listData?.permissionRuleList : undefined;
  return useMemo(() => {
    // Every answer re-asks what each mounted hook shows, since a change can take though its
    // answer could not be read, and urql's cache knows no list it has not
    // answered yet. A refusal is drawn until the next mutation; a change that
    // took though its answer could not be read is taken, and says so.
    const run = async (mutation: Promise<{ error?: CombinedError }>) => {
      const answer = await mutation;
      permissionsChanged.dispatchEvent(new Event('change'));
      const refusal = refusalOf(answer.error);
      setError(refusal);
      return refusal === null || savedUnread(answer.error);
    };
    return {
      settings,
      rules,
      ruleListError,
      readError,
      readingSettings,
      retry: refresh,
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
    readError,
    readingSettings,
    refresh,
    error,
    setDefaultMode,
    setMode,
    clearMode,
    addRule,
    updateRule,
    removeRule,
  ]);
}
