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

// One scope's variables, the ones the user gives their commands, and the user's
// two changes: set and remove; and the import from the login shell. The one
// reader of the queries and the mutations. After each change the list is asked
// again; another window can change it, so it is also asked again on focus.
// A list carries no value: a value is read one at a time, only to be shown,
// through uncachedQuery, so the webview holds it only while it is shown.
import { useCallback, useEffect, useState } from 'react';
import { type CombinedError, useClient, useQuery } from 'urql';

import { graphql } from '@/gql';
import type { EnvVarShellCandidatesGetQuery, EnvVarsGetQuery, EnvVarTarget } from '@/gql/graphql';
import { refusalOf, savedUnread, SHOWS_OWN_ERROR } from '@/lib/graphql/refusal';
import { uncachedQuery } from '@/lib/graphql/uncached-query';
import { useMutationShowingOwnError } from '@/lib/graphql/use-mutation-showing-own-error';

const EnvVarsGetDocument = graphql(`
  query EnvVarsGet($clusterID: ClusterID) {
    envVarsGet(clusterID: $clusterID) {
      name
      target
      refusal
      updatedAt
    }
  }
`);

const EnvVarSetMutation = graphql(`
  mutation EnvVarSet($clusterID: ClusterID, $name: String!, $value: String!, $target: EnvVarTarget!) {
    envVarSet(clusterID: $clusterID, name: $name, value: $value, target: $target) {
      name
    }
  }
`);

const EnvVarRemoveMutation = graphql(`
  mutation EnvVarRemove($clusterID: ClusterID, $name: String!) {
    envVarRemove(clusterID: $clusterID, name: $name) {
      name
    }
  }
`);

const EnvVarShellCandidatesGetDocument = graphql(`
  query EnvVarShellCandidatesGet {
    envVarShellCandidatesGet {
      name
    }
  }
`);

const EnvVarValueGetDocument = graphql(`
  query EnvVarValueGet($clusterID: ClusterID, $name: String!) {
    envVarValueGet(clusterID: $clusterID, name: $name)
  }
`);

const EnvVarShellValueGetDocument = graphql(`
  query EnvVarShellValueGet($name: String!) {
    envVarShellValueGet(name: $name)
  }
`);

const EnvVarsImportMutation = graphql(`
  mutation EnvVarsImport($names: [String!]!) {
    envVarsImport(names: $names) {
      name
    }
  }
`);

export type EnvVar = EnvVarsGetQuery['envVarsGet'][number];
export type EnvVarShellCandidate = EnvVarShellCandidatesGetQuery['envVarShellCandidatesGet'][number];
export type { EnvVarTarget };

/** A value read to be shown: the value, or why it could not be read. */
export type ValueRead = { value: string } | { error: string };

// valueRead is a read's answer: its value, or the refusal, or gone when it is null.
function valueRead(value: string | null | undefined, error: CombinedError | undefined, gone: string): ValueRead {
  const refusal = refusalOf(error);
  if (refusal !== null) return { error: refusal };
  return value == null ? { error: gone } : { value };
}

export type EnvVars = {
  /** In the order added; undefined until Local-Server has answered for this scope. */
  vars: EnvVar[] | undefined;
  /** Why the list could not be read, or null. */
  loadError: string | null;
  /** A set or a remove is in flight. */
  changing: boolean;
  /** This scope's last remove's refusal, until the next change starts. */
  removeError: string | null;
  /** Sets name to value for target's commands; answers the refusal, or null once it is taken. */
  set: (name: string, value: string, target: EnvVarTarget) => Promise<string | null>;
  remove: (name: string) => Promise<void>;
  /** Asks for the list again. */
  reload: () => void;
  /** Reads one variable's value, to show it. */
  readValue: (name: string) => Promise<ValueRead>;
};

/** The variables of one cluster's chats, or with null every cluster's. */
export function useEnvVars(clusterID: string | null): EnvVars {
  const [{ data, error: loadError, operation }, reexecute] = useQuery({
    query: EnvVarsGetDocument,
    variables: { clusterID },
    requestPolicy: 'cache-and-network',
  });
  // A set is sent through the client, never useMutation, whose state would keep
  // the value it sent while this hook is mounted.
  const client = useClient();
  const [, removeMutation] = useMutationShowingOwnError(EnvVarRemoveMutation);
  const [changing, setChanging] = useState(false);
  const [removeError, setRemoveError] = useState<{ clusterID: string | null; text: string | null }>({
    clusterID,
    text: null,
  });
  // urql keeps the last scope's answer while it asks for the next, and a
  // change from what is drawn acts on this scope: another scope's list is none.
  const answered = (operation?.variables.clusterID ?? null) === clusterID;

  const askAgain = useCallback(() => reexecute({ requestPolicy: 'network-only' }), [reexecute]);
  useEffect(() => {
    window.addEventListener('focus', askAgain);
    return () => window.removeEventListener('focus', askAgain);
  }, [askAgain]);

  const set = useCallback(
    async (name: string, value: string, target: EnvVarTarget) => {
      setChanging(true);
      setRemoveError({ clusterID, text: null });
      const { error } = await client
        .mutation(EnvVarSetMutation, { clusterID, name, value, target }, SHOWS_OWN_ERROR)
        .toPromise();
      setChanging(false);
      askAgain();
      return refusalOf(error);
    },
    [clusterID, client, askAgain],
  );

  const remove = useCallback(
    async (name: string) => {
      setChanging(true);
      setRemoveError({ clusterID, text: null });
      const { error } = await removeMutation({ clusterID, name });
      setChanging(false);
      setRemoveError({ clusterID, text: refusalOf(error) });
      askAgain();
    },
    [clusterID, removeMutation, askAgain],
  );

  const readValue = useCallback(
    async (name: string) => {
      const { data: read, error } = await uncachedQuery(EnvVarValueGetDocument, { clusterID, name });
      return valueRead(read?.envVarValueGet, error, 'That variable is not set.');
    },
    [clusterID],
  );

  return {
    vars: answered ? data?.envVarsGet : undefined,
    loadError: answered ? refusalOf(loadError) : null,
    changing,
    removeError: removeError.clusterID === clusterID ? removeError.text : null,
    set,
    remove,
    reload: askAgain,
    readValue,
  };
}

export type EnvVarImport = {
  /** What the login shell offers, by name; undefined until Local-Server has answered. */
  candidates: EnvVarShellCandidate[] | undefined;
  /** Why the shell's variables could not be read, or null. */
  loadError: string | null;
  /** An import is in flight. */
  importing: boolean;
  /** Reads the value the shell exports now for a name offered, to show it. Runs the shell once. */
  readValue: (name: string) => Promise<ValueRead>;
  /** Adds names to every cluster's variables for sandboxed commands; answers the refusal, or null once taken, the list read back or not. */
  importNames: (names: string[]) => Promise<string | null>;
};

async function readShellValue(name: string): Promise<ValueRead> {
  const { data, error } = await uncachedQuery(EnvVarShellValueGetDocument, { name });
  return valueRead(data?.envVarShellValueGet, error, 'Your shell no longer offers that variable.');
}

// The candidates hold no EnvVar, which urql's cache would read off the answer,
// so an import sent from another opening would not refresh them.
const CANDIDATES_CONTEXT = { additionalTypenames: ['EnvVar'] };

/** The import from the login shell. It reads the shell when it mounts: mount it only while it is shown. */
export function useEnvVarImport(): EnvVarImport {
  // Paused once an import is sent, keeping its answer: the import's EnvVars
  // would otherwise have urql ask again, running the shell for nothing.
  const [sent, setSent] = useState(false);
  const [{ data, error: loadError }] = useQuery({
    query: EnvVarShellCandidatesGetDocument,
    requestPolicy: 'network-only',
    context: CANDIDATES_CONTEXT,
    pause: sent,
  });
  const [, importMutation] = useMutationShowingOwnError(EnvVarsImportMutation);
  const [importing, setImporting] = useState(false);

  const importNames = useCallback(
    async (names: string[]) => {
      setSent(true);
      setImporting(true);
      const { error } = await importMutation({ names });
      setImporting(false);
      // A list that could not be read back is still an import that took.
      return savedUnread(error) ? null : refusalOf(error);
    },
    [importMutation],
  );

  return {
    candidates: data?.envVarShellCandidatesGet,
    loadError: refusalOf(loadError),
    importing,
    readValue: readShellValue,
    importNames,
  };
}
