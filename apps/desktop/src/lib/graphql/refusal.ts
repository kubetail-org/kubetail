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

import type { CombinedError, OperationContext } from 'urql';

/** What a refused operation said, in the user's words: its first GraphQL error, else the transport's. */
export function refusalOf(error: CombinedError | undefined): string | null {
  if (!error) return null;
  return error.graphQLErrors[0]?.message ?? error.message;
}

/** Whether a mutation's write took though its answer could not be read after (`KUBETAIL_SAVED_UNREAD`): taken, not refused. */
export function savedUnread(error: CombinedError | undefined): boolean {
  return error?.graphQLErrors[0]?.extensions?.code === 'KUBETAIL_SAVED_UNREAD';
}

/**
 * What `FailedWriteNotice` shows for a failed write. A `KUBETAIL_` code carries
 * words Local-Server fixed, but a validation error naming a `rule` carries the
 * refusing check's, which can name a path, as can any uncoded message. Undefined
 * for a write that took.
 */
export function failedWriteOf(error: CombinedError): string | undefined {
  if (savedUnread(error)) return undefined;
  if (error.networkError) return 'Local-Server could not be reached.';
  const first = error.graphQLErrors[0];
  const code = first?.extensions?.code;
  if (typeof code !== 'string' || !code.startsWith('KUBETAIL_') || first.extensions.rule !== undefined) {
    return 'Kubetail could not make that change.';
  }
  return first.message;
}

/** A mutation's context when its view draws every refusal: `FailedWriteNotice` then leaves it out. */
export const SHOWS_OWN_ERROR = { showsOwnError: true } as const satisfies Partial<OperationContext>;

/**
 * A mutation's context when its view draws the refusals with these codes alone:
 * `FailedWriteNotice` leaves those out and shows every other failure.
 */
export const showsOwnRefusals = (codes: Iterable<string>) =>
  ({ ownRefusals: new Set(codes) }) satisfies Partial<OperationContext>;

/** Whether the view that sent a mutation draws its failure `error` itself, by `SHOWS_OWN_ERROR` or `showsOwnRefusals`. */
export function drawsOwnError(error: CombinedError, context: Partial<OperationContext>): boolean {
  if (context.showsOwnError === true) return true;
  const code = error.graphQLErrors[0]?.extensions?.code;
  const own: unknown = context.ownRefusals;
  return !error.networkError && typeof code === 'string' && own instanceof Set && own.has(code);
}
