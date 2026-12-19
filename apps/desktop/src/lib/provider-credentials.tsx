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

// Where each provider's credential comes from, the two mutations that
// save and remove a key, the provider's switch and its key page. A key passes
// through here once, in a mutation's variables, and is never kept: no operation
// result is held in React state.
import { useCallback, useMemo, useRef } from 'react';
import { type CombinedError, useClient } from 'urql';

import { graphql } from '@/gql';
import type { ModelProviderCredentialSource, ModelProviderCredentialsStateWatchSubscription } from '@/gql/graphql';
import { SHOWS_OWN_ERROR } from '@/lib/graphql/refusal';
import { stateWatchReducer } from '@/lib/graphql/state-watch';
import { type SubscriptionPhase, useFoldedSubscription } from '@/lib/graphql/use-folded-subscription';

export type { ModelProviderCredentialSource };

export type ModelProviderCredentialState =
  ModelProviderCredentialsStateWatchSubscription['modelProviderCredentialsStateWatch'][number];

/** A credential's line until the launch has read the keyring. */
export const CHECKING_KEYCHAIN = 'Checking your keychain…';

/** A save's outcome: Local-Server's refusal by its code, or any other failure. */
export type SaveKeyResult = 'saved' | 'bad-key' | 'not-saved' | 'failed';

export type ProviderCredentials = {
  credentials: ModelProviderCredentialState[];
  // The watch's first frame has landed; nothing draws before it.
  snapshotComplete: boolean;
  // `credentials` is current, not held through a reconnect: a save or an Enable waits on it.
  live: boolean;
  // Tells a watch still loading from one refused before its first frame.
  phase: SubscriptionPhase;
  saveKey: (providerID: string, key: string) => Promise<SaveKeyResult>;
  // True once the saved key is gone.
  deleteKey: (providerID: string) => Promise<boolean>;
  // True once the provider is on or off.
  setEnabled: (providerID: string, enabled: boolean) => Promise<boolean>;
};

const ModelProviderCredentialsStateWatchDocument = graphql(`
  subscription ModelProviderCredentialsStateWatch {
    modelProviderCredentialsStateWatch {
      id
      label
      keyVariable
      host
      source
      hasEnvironmentKey
      hasSavedKey
      failure
      enabled
    }
  }
`);

const ModelProviderKeySaveDocument = graphql(`
  mutation ModelProviderKeySave($providerID: String!, $key: String!) {
    modelProviderKeySave(providerID: $providerID, key: $key)
  }
`);

const ModelProviderKeyDeleteDocument = graphql(`
  mutation ModelProviderKeyDelete($providerID: String!) {
    modelProviderKeyDelete(providerID: $providerID)
  }
`);

const ModelProviderEnabledSetDocument = graphql(`
  mutation ModelProviderEnabledSet($providerID: String!, $enabled: Boolean!) {
    modelProviderEnabledSet(providerID: $providerID, enabled: $enabled)
  }
`);

const ModelProviderKeysOpenDocument = graphql(`
  mutation ModelProviderKeysOpen($providerID: String!) {
    modelProviderKeysOpen(providerID: $providerID)
  }
`);

const NO_CREDENTIALS: ModelProviderCredentialState[] = [];

export function useProviderCredentials(): ProviderCredentials {
  const { data, phase } = useFoldedSubscription<
    ModelProviderCredentialsStateWatchSubscription,
    ModelProviderCredentialState[]
  >(
    { query: ModelProviderCredentialsStateWatchDocument },
    stateWatchReducer((next) => next.modelProviderCredentialsStateWatch),
    { unshared: true },
  );
  const client = useClient();
  // Not useMutation: its state would hold the operation, and with it the key.
  const saveKey = useCallback(
    async (providerID: string, key: string): Promise<SaveKeyResult> => {
      const { error } = await client
        .mutation(ModelProviderKeySaveDocument, { providerID, key }, SHOWS_OWN_ERROR)
        .toPromise();
      if (!error) return 'saved';
      switch (codeOf(error)) {
        case 'KUBETAIL_VALIDATION_ERROR':
          return 'bad-key';
        case 'KUBETAIL_MODEL_PROVIDER_KEY_NOT_SAVED':
          return 'not-saved';
        default:
          return 'failed';
      }
    },
    [client],
  );
  const deleteKey = useCallback(
    async (providerID: string) => {
      const { error } = await client.mutation(ModelProviderKeyDeleteDocument, { providerID }).toPromise();
      return !error;
    },
    [client],
  );
  const setEnabled = useCallback(
    async (providerID: string, enabled: boolean) => {
      const { error } = await client.mutation(ModelProviderEnabledSetDocument, { providerID, enabled }).toPromise();
      return !error;
    },
    [client],
  );
  return useMemo(
    () => ({
      credentials: data ?? NO_CREDENTIALS,
      snapshotComplete: data !== undefined,
      live: phase === 'live',
      phase,
      saveKey,
      deleteKey,
      setEnabled,
    }),
    [data, phase, saveKey, deleteKey, setEnabled],
  );
}

/**
 * Opens the page where the user makes a provider's API key in the browser, and
 * says whether it opened. Local-Server holds each address and refuses a provider
 * with none. A call while the provider's page is opening joins that open, so a
 * dialog closed and reopened meanwhile cannot open a second tab.
 */
export function useOpenModelProviderKeys(): (providerID: string) => Promise<boolean> {
  const client = useClient();
  const opening = useRef(new Map<string, Promise<boolean>>());
  return useCallback(
    (providerID: string) => {
      let open = opening.current.get(providerID);
      if (!open) {
        open = client
          .mutation(ModelProviderKeysOpenDocument, { providerID }, SHOWS_OWN_ERROR)
          .toPromise()
          .then(
            ({ error }) => !error,
            () => false,
          )
          .finally(() => opening.current.delete(providerID));
        opening.current.set(providerID, open);
      }
      return open;
    },
    [client],
  );
}

function codeOf(error: CombinedError): unknown {
  return error.graphQLErrors[0]?.extensions?.code;
}
