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

import { useCallback } from 'react';
import {
  useMutation,
  type AnyVariables,
  type DocumentInput,
  type OperationContext,
  type UseMutationResponse,
} from 'urql';

import { SHOWS_OWN_ERROR } from '@/lib/graphql/refusal';

/** `useMutation` for a view that draws its own refusal, which `FailedWriteNotice` then leaves out. */
export function useMutationShowingOwnError<Data, Variables extends AnyVariables>(
  query: DocumentInput<Data, Variables>,
): UseMutationResponse<Data, Variables> {
  const [state, execute] = useMutation(query);
  const executeShowingOwnError = useCallback(
    (variables: Variables, context?: Partial<OperationContext>) =>
      execute(variables, { ...context, ...SHOWS_OWN_ERROR }),
    [execute],
  );
  return [state, executeShowingOwnError];
}
