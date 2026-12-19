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

import { act, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Client, fetchExchange } from 'urql';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { ClusterDefaultSetMutation, ClusterEnabledSetMutation } from '@/lib/cluster-mutations';
import { reportError } from '@/lib/error-bus';
import { errorReportExchange } from '@/lib/graphql/error-exchange';
import { SHOWS_OWN_ERROR } from '@/lib/graphql/refusal';

import { DISMISS_AFTER_MS, FailedWriteNotice } from './failed-write-notice';

// Helpers -------------------------------------------------------------

afterEach(() => {
  vi.useRealTimers();
});

const notice = () => screen.queryByRole('alert');

const advance = (ms: number) =>
  act(() => {
    vi.advanceTimersByTime(ms);
  });

const report = (failedWrite?: string) => act(() => reportError({ source: 'graphql', message: 'failed', failedWrite }));

// A client whose every answer is `answer`'s, behind the app's error exchange.
function clientAnswering(answer: () => Promise<Response>) {
  return new Client({ url: 'tauri://graphql', exchanges: [errorReportExchange, fetchExchange], fetch: answer });
}

// A refusal with Local-Server's fixed words, as each cluster write can get.
const refusal = (message: string, code: string) => () =>
  Promise.resolve(
    new Response(JSON.stringify({ data: null, errors: [{ message, extensions: { code } }] }), {
      status: 200,
      headers: { 'content-type': 'application/json' },
    }),
  );

// Tests ---------------------------------------------------------------

describe('FailedWriteNotice', () => {
  it('shows nothing until a write fails', () => {
    render(<FailedWriteNotice />);
    expect(notice()).not.toBeInTheDocument();
  });

  it('shows nothing for an error that is no failed write', () => {
    render(<FailedWriteNotice />);
    report();
    expect(notice()).not.toBeInTheDocument();
  });

  // A default is refused for a cluster another window disabled first (`ErrCannotBeDefault`).
  it.each([
    [
      'enable',
      'Record not found',
      'KUBETAIL_RECORD_NOT_FOUND',
      (client: Client) => client.mutation(ClusterEnabledSetMutation, { id: 'c1', enabled: true }),
    ],
    [
      'disable',
      'Record not found',
      'KUBETAIL_RECORD_NOT_FOUND',
      (client: Client) => client.mutation(ClusterEnabledSetMutation, { id: 'c1', enabled: false }),
    ],
    [
      'default',
      'Validation error',
      'KUBETAIL_VALIDATION_ERROR',
      (client: Client) => client.mutation(ClusterDefaultSetMutation, { id: 'c1', isDefault: true }),
    ],
  ])("shows the server's message for a refused cluster %s", async (_, message, code, send) => {
    render(<FailedWriteNotice />);
    const client = clientAnswering(refusal(message, code));
    await act(async () => {
      await send(client).toPromise();
    });
    expect(notice()).toHaveTextContent(message);
  });

  it('shows nothing for a write whose view draws its own refusal', async () => {
    render(<FailedWriteNotice />);
    const client = clientAnswering(refusal('Record not found', 'KUBETAIL_RECORD_NOT_FOUND'));
    const { error } = await act(() =>
      client.mutation(ClusterEnabledSetMutation, { id: 'c1', enabled: true }, SHOWS_OWN_ERROR).toPromise(),
    );
    expect(error).toBeDefined();
    expect(notice()).not.toBeInTheDocument();
  });

  it('spells out characters the message would hide', () => {
    render(<FailedWriteNotice />);
    report('bad\u202Ename');
    expect(notice()).toHaveTextContent('bad\\u{202E}name');
    expect(screen.getByTitle('An invisible character')).toHaveTextContent('\\u{202E}');
  });

  it('closes on Dismiss', async () => {
    render(<FailedWriteNotice />);
    report('refused');
    await userEvent.click(screen.getByRole('button', { name: 'Dismiss' }));
    expect(notice()).not.toBeInTheDocument();
  });

  it('dismisses itself, so nothing stale stays', () => {
    vi.useFakeTimers();
    render(<FailedWriteNotice />);
    report('refused');

    advance(DISMISS_AFTER_MS - 1);
    expect(notice()).toBeInTheDocument();
    advance(1);
    expect(notice()).not.toBeInTheDocument();
  });

  it('shows the latest failure and restarts the countdown', () => {
    vi.useFakeTimers();
    render(<FailedWriteNotice />);
    report('first');
    advance(DISMISS_AFTER_MS - 1_000);

    report('second');
    // The first failure's deadline passes; the second one's has not.
    advance(1_000);
    expect(notice()).toHaveTextContent('second');

    advance(DISMISS_AFTER_MS);
    expect(notice()).not.toBeInTheDocument();
  });

  it('stops listening once unmounted', () => {
    vi.useFakeTimers();
    const { unmount } = render(<FailedWriteNotice />);
    unmount();
    report('after unmount');
    // A listener left on the bus would start its countdown.
    expect(vi.getTimerCount()).toBe(0);
    expect(notice()).not.toBeInTheDocument();
  });
});
