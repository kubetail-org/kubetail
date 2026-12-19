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
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { onError, type AppError } from '@/lib/error-bus';
import { SHOWS_OWN_ERROR, showsOwnRefusals } from '@/lib/graphql/refusal';

// Mocks ---------------------------------------------------------------

// The exchange's whole surface is the `onError` callback it hands urql, so capture
// the config rather than driving an operation stream through the real exchange.
const { mapExchangeMock } = vi.hoisted(() => ({ mapExchangeMock: vi.fn() }));
vi.mock('urql', async (importOriginal) => ({
  ...(await importOriginal<typeof import('urql')>()),
  mapExchange: mapExchangeMock,
}));

await import('./error-exchange');

const report = mapExchangeMock.mock.calls[0][0].onError as (
  error: CombinedError,
  operation: { kind: string; context: Record<string, unknown> },
) => void;

// Helpers -------------------------------------------------------------

let reported: AppError[];
let unsubscribe: () => void;

beforeEach(() => {
  reported = [];
  unsubscribe?.();
  unsubscribe = onError((err) => reported.push(err));
});

const refused = (message: string) =>
  new CombinedError({ graphQLErrors: [{ message, extensions: { code: 'KUBETAIL_CONFLICT' } }] });
const unreachable = (message: string) => new CombinedError({ networkError: new Error(message) });

// Tests ---------------------------------------------------------------

describe('errorReportExchange', () => {
  it('reports a failed query on the bus', () => {
    report(refused('query failed'), { kind: 'query', context: {} });
    expect(reported).toHaveLength(1);
    expect(reported[0]).toMatchObject({ source: 'graphql', message: '[GraphQL] query failed' });
  });

  it('prefers the network message, which names the actual failure', () => {
    // "Local-Server unreachable" beats urql's "[Network] …".
    report(unreachable('server unreachable'), { kind: 'query', context: {} });
    expect(reported[0].message).toBe('server unreachable');
  });

  it('marks a subscription failure as one', () => {
    report(refused('watch died'), { kind: 'subscription', context: {} });
    expect(reported[0].source).toBe('subscription');
  });

  it('carries the urql error as the cause', () => {
    const error = refused('boom');
    report(error, { kind: 'mutation', context: {} });
    expect(reported[0].cause).toBe(error);
    expect(reported[0].source).toBe('graphql');
  });

  it("gives a failed mutation the server's message to show", () => {
    report(refused('Conflict'), { kind: 'mutation', context: {} });
    expect(reported[0].failedWrite).toBe('Conflict');
  });

  it('leaves out a mutation whose view draws its own refusal', () => {
    report(refused('refused'), { kind: 'mutation', context: SHOWS_OWN_ERROR });
    expect(reported).toHaveLength(1);
    expect(reported[0].failedWrite).toBeUndefined();
  });

  it('leaves out a refusal whose code the view draws, and shows any other failure', () => {
    const context = showsOwnRefusals(['KUBETAIL_CONFLICT']);
    report(refused('drawn'), { kind: 'mutation', context });
    expect(reported[0].failedWrite).toBeUndefined();

    const other = new CombinedError({ graphQLErrors: [{ message: 'Other', extensions: { code: 'KUBETAIL_OTHER' } }] });
    report(other, { kind: 'mutation', context });
    expect(reported[1].failedWrite).toBe('Other');

    report(unreachable('gone'), { kind: 'mutation', context });
    expect(reported[2].failedWrite).toBe('Local-Server could not be reached.');

    report(new CombinedError({ graphQLErrors: [{ message: 'uncoded' }] }), { kind: 'mutation', context });
    expect(reported[3].failedWrite).toBe('Kubetail could not make that change.');
  });

  it.each(['query', 'subscription'])('leaves out a failed %s, which its view draws', (kind) => {
    report(refused('refused'), { kind, context: {} });
    expect(reported[0].failedWrite).toBeUndefined();
  });
});
