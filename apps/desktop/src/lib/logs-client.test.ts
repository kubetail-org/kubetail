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

import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { compareTimestamps } from '@/lib/log-viewer';
import type { TailFrame, Page } from '@/lib/log-viewer';
import type { LogsViewAction } from '@/lib/logs-view';
import { mockTauriCore } from '@/test-utils';

const { invokeMock, channels, channelFor, factory } = mockTauriCore();
vi.mock('@tauri-apps/api/core', () => factory());

const { reportError } = vi.hoisted(() => ({ reportError: vi.fn() }));
vi.mock('@/lib/error-bus', () => ({ reportError, errorMessage: String, toError: (e: unknown) => e }));

const { createGraphqlClient } = await import('@/lib/graphql/client');
const { createLogsClient } = await import('./logs-client');

// The action as the chat's query hands it over, `__typename`s and all.
const action = {
  __typename: 'LogsViewAction',
  sources: [
    {
      __typename: 'LogsViewSource',
      namespace: 'prod',
      kind: 'Deployment',
      name: 'webapp',
      containers: ['app'],
      allContainers: false,
      previous: false,
    },
  ],
  filters: [{ __typename: 'LogsViewFilter', field: 'Node', values: ['node-a'] }],
  grep: 'error',
  anchor: { __typename: 'LogsViewAnchor', kind: 'Tail', at: null },
  pinToEnd: true,
} as unknown as LogsViewAction;

const SCOPE = {
  sources: [
    {
      namespace: 'prod',
      kind: 'Deployment',
      name: 'webapp',
      containers: ['app'],
      allContainers: false,
      previous: false,
    },
  ],
  filters: [{ field: 'Node', values: ['node-a'] }],
  grep: 'error',
};

// Line 2 carries a hole before it, and line 3 was cut.
const hole = { after: '2026-10-17T11:00:00Z', before: '2026-10-17T12:00:02Z' };

const record = (i: number, container = 'app', timestamp = `2026-10-17T12:00:0${i}Z`) => ({
  __typename: 'LogRecord',
  timestamp,
  message: `line ${i}`,
  truncatedBytes: i === 3 ? 2048 : 0,
  cursor: `c${i}`,
  stream: {
    __typename: 'LogStream',
    namespace: 'prod',
    podName: 'webapp-1',
    containerName: container,
    previous: false,
    instance: `containerd://${container}`,
  },
  place: { __typename: 'LogPlace', nodeName: 'node-a', region: 'r', zone: 'z', os: 'linux', arch: 'amd64' },
  gap: i === 2 ? { __typename: 'LogGap', ...hole } : null,
});

const line = (i: number) => ({
  timestamp: `2026-10-17T12:00:0${i}Z`,
  message: `line ${i}`,
  truncatedBytes: i === 3 ? 2048 : 0,
  cursor: `c${i}`,
  stream: {
    namespace: 'prod',
    podName: 'webapp-1',
    containerName: 'app',
    previous: false,
    instance: 'containerd://app',
  },
  place: { nodeName: 'node-a', region: 'r', zone: 'z', os: 'linux', arch: 'amd64' },
  gap: i === 2 ? hole : null,
});

// The sidecar's instance, excluded as the wire names it, and as the library holds it.
const exclusionRecord = (token = 'x-sidecar') => ({
  __typename: 'LogExclusion',
  stream: {
    __typename: 'LogStream',
    namespace: 'prod',
    podName: 'webapp-1',
    containerName: 'sidecar',
    previous: false,
    instance: 'containerd://sidecar',
  },
  reason: 'read-failed',
  message: 'the node answered 503',
  token,
});

const exclusion = (token = 'x-sidecar') => ({
  stream: {
    namespace: 'prod',
    podName: 'webapp-1',
    containerName: 'sidecar',
    previous: false,
    instance: 'containerd://sidecar',
  },
  reason: 'read-failed',
  message: 'the node answered 503',
  token,
});

type Request = Record<string, unknown>;
type Answer = {
  records: unknown[];
  page: { prev: string | null; next: string | null; follow: string | null };
  notices: unknown[];
  excluded: unknown[];
};

const answerOf = (records: unknown[], over: Partial<Answer> = {}): Answer => ({
  records,
  page: { prev: null, next: null, follow: null },
  notices: [],
  excluded: [],
  ...over,
});

// What Local-Server answers each `logsFetch` request: a page, or GraphQL errors.
let respond: (request: Request) => Answer | { errors: unknown[] } = () => answerOf([]);

const failed = vi.fn();
// A view with no exclusion.
const noExclusions = (): string[] => [];

const asked = (): Request[] =>
  invokeMock.mock.calls
    .filter(([cmd]) => cmd === 'graphql_query')
    .map(
      ([, arg]) =>
        (JSON.parse((arg as { body: string }).body) as { variables: { request: Request } }).variables.request,
    );

const dialed = () =>
  invokeMock.mock.calls
    .filter(([cmd]) => cmd === 'graphql_subscribe')
    .map(([, arg]) => (arg as { variables: unknown }).variables);

const push = (msg: object) => channelFor('logsTail').onmessage!(JSON.stringify(msg));
const frame = (logsTail: object) => push({ type: 'next', payload: { data: { logsTail } } });

// The async `graphql_subscribe` ack, without advancing fake timers.
const flush = async () => {
  await Promise.resolve();
  await Promise.resolve();
};

beforeEach(() => {
  let id = 0;
  invokeMock.mockReset();
  channels.length = 0;
  respond = () => answerOf([]);
  invokeMock.mockImplementation(async (cmd: string, arg: { body: string }) => {
    if (cmd === 'graphql_subscribe') {
      id += 1;
      return id;
    }
    if (cmd === 'graphql_query') {
      const { request } = (JSON.parse(arg.body) as { variables: { request: Request } }).variables;
      const answer = respond(request);
      const body = 'errors' in answer ? { data: null, errors: answer.errors } : { data: { logsFetch: answer } };
      return { status: 200, body: JSON.stringify(body) };
    }
    return undefined;
  });
  reportError.mockReset();
  failed.mockReset();
});

afterEach(() => {
  vi.useRealTimers();
});

const client = () => createLogsClient(createGraphqlClient(), 'cluster-1', action);

describe('fetch', () => {
  it('reads First from the scope, oldest first, and passes the page through', async () => {
    const notices = [{ __typename: 'LogNotice', code: 'stream-skipped', message: 'prod/db-0/app: forbidden' }];
    respond = () => answerOf([record(2), record(3)], { page: { prev: null, next: 'n1', follow: null }, notices });
    const page = await client().fetch({ kind: 'First', limit: 10 });
    expect(asked()).toEqual([{ scope: SCOPE, pageFrom: 'First', pageSize: 10 }]);
    expect(page).toEqual<Page>({
      lines: [line(2), line(3)],
      edges: { prev: null, next: 'n1', follow: null },
      anchor: null,
      notices: [{ code: 'stream-skipped', message: 'prod/db-0/app: forbidden' }],
      excluded: [],
    });
  });

  it('sends the view’s exclusions with every kind of page, and none for a query with none', async () => {
    const excluded = ['x-sidecar'];
    await client().fetch({ kind: 'Last', limit: 5, excluded });
    await client().fetch({ kind: 'Continue', cursor: 'p1', seen: null, limit: 5, excluded });
    await client().fetch({ kind: 'Until', at: '2026-10-17T12:00:05Z', seen: [], limit: 5, excluded });
    await client().fetch({ kind: 'Since', at: '2026-10-17T12:00:05Z', seen: [], limit: 5, excluded });
    await client().fetch({ kind: 'Last', limit: 5 });
    expect(asked().map((request) => request.excluded)).toEqual([excluded, excluded, excluded, excluded, undefined]);
  });

  it('passes a page’s exclusions through, each with its instance', async () => {
    respond = () => answerOf([record(1)], { excluded: [exclusionRecord()] });
    const page = await client().fetch({ kind: 'First', limit: 10 });
    expect(page.excluded).toEqual([exclusion()]);
    expect(page.lines[0].stream.instance).toBe('containerd://app');
  });

  it("sends a source's UID, binding it to its object, and none for a source bound to none", async () => {
    const bound = { ...action, sources: [{ ...action.sources[0], uid: 'u1' }] };
    await createLogsClient(createGraphqlClient(), 'cluster-1', bound).fetch({ kind: 'First', limit: 10 });
    await client().fetch({ kind: 'First', limit: 10 });
    const [first, second] = asked();
    const boundScope = { ...SCOPE, sources: [{ ...SCOPE.sources[0], uid: 'u1' }] };
    expect(first).toEqual({ scope: boundScope, pageFrom: 'First', pageSize: 10 });
    expect(JSON.stringify(second)).not.toContain('uid');
  });

  it('reads Last from the scope', async () => {
    respond = () => answerOf([record(1)], { page: { prev: 'p1', next: null, follow: 'f1' } });
    const page = await client().fetch({ kind: 'Last', limit: 5 });
    expect(asked()).toEqual([{ scope: SCOPE, pageFrom: 'Last', pageSize: 5 }]);
    expect(page.edges).toEqual({ prev: 'p1', next: null, follow: 'f1' });
  });

  it('sends a Continue as its cursor and `seen`, and nothing of the scope', async () => {
    await client().fetch({ kind: 'Continue', cursor: 'n1', seen: ['c4', 'c7'], limit: 20 });
    await client().fetch({ kind: 'Continue', cursor: 'p1', seen: null, limit: 20 });
    expect(asked()).toEqual([
      { cursor: 'n1', seen: ['c4', 'c7'], pageSize: 20 },
      { cursor: 'p1', seen: null, pageSize: 20 },
    ]);
  });

  it('reads an Until and a Since as one first page each, the bound as given, with `seen`', async () => {
    const at = '2026-10-17T12:00:05.000000001Z';
    await client().fetch({ kind: 'Until', at, seen: ['c1'], limit: 7 });
    await client().fetch({ kind: 'Since', at, seen: ['c2', 'c3'], limit: 8 });
    expect(asked()).toEqual([
      { scope: SCOPE, until: at, seen: ['c1'], pageFrom: 'Last', pageSize: 7 },
      { scope: SCOPE, since: at, seen: ['c2', 'c3'], pageFrom: 'First', pageSize: 8 },
    ]);
  });

  it('asks the server again for a query it asked before, whose answer changed', async () => {
    const logs = client();
    respond = () => answerOf([record(1)], { page: { prev: null, next: null, follow: 'f' } });
    await logs.fetch({ kind: 'Continue', cursor: 'f', seen: [], limit: 10 });
    respond = () => answerOf([record(2)], { page: { prev: null, next: null, follow: 'f' } });
    const again = await logs.fetch({ kind: 'Continue', cursor: 'f', seen: [], limit: 10 });
    expect(asked()).toHaveLength(2);
    expect(again.lines).toEqual([line(2)]);
  });

  it('rejects with the server’s words for a cursor it refused', async () => {
    respond = () => ({
      errors: [{ message: 'the cursor is not one this server wrote', extensions: { rule: 'cursor-invalid' } }],
    });
    await expect(client().fetch({ kind: 'Continue', cursor: 'old', seen: null, limit: 10 })).rejects.toThrow(
      'the cursor is not one this server wrote',
    );
  });

  it('rejects with a reason of its own for an answer with no page and no error', async () => {
    invokeMock.mockImplementation(async () => ({ status: 200, body: JSON.stringify({ data: null }) }));
    await expect(client().fetch({ kind: 'Continue', cursor: 'f', seen: null, limit: 10 })).rejects.toThrow(
      'the logs request returned no page',
    );
  });
});

describe('fetch At', () => {
  const AT = '2026-10-17T12:00:05Z';

  it('reads both halves, the older ending the nanosecond before the moment', async () => {
    await client().fetch({ kind: 'At', at: AT, limit: 4 });
    expect(asked()).toEqual(
      expect.arrayContaining([
        { scope: SCOPE, since: AT, pageFrom: 'First', pageSize: 4 },
        { scope: SCOPE, until: '2026-10-17T12:00:04.999999999Z', pageFrom: 'Last', pageSize: 4 },
      ]),
    );
    expect(asked()).toHaveLength(2);
  });

  it('joins the older half then the newer, with the older’s `prev`, the newer’s `next` and `follow`, and the anchor between', async () => {
    respond = (request) =>
      request.pageFrom === 'Last'
        ? answerOf([record(3), record(4)], {
            page: { prev: 'p', next: 'ignored', follow: null },
            notices: [{ code: 'a', message: 'older' }],
          })
        : answerOf([record(5), record(6), record(7)], {
            page: { prev: 'ignored', next: null, follow: 'f' },
            notices: [{ code: 'b', message: 'newer' }],
          });
    const page = await client().fetch({ kind: 'At', at: AT, limit: 4 });
    expect(page.lines.map((l) => l.cursor)).toEqual(['c3', 'c4', 'c5', 'c6', 'c7']);
    expect(page.edges).toEqual({ prev: 'p', next: null, follow: 'f' });
    expect(page.anchor).toBe(2);
    expect(page.notices).toEqual([
      { code: 'a', message: 'older' },
      { code: 'b', message: 'newer' },
    ]);
  });

  it('sends the exclusions with both halves, and answers those of both', async () => {
    respond = (request) =>
      request.pageFrom === 'Last'
        ? answerOf([], { excluded: [exclusionRecord()] })
        : answerOf([], { excluded: [exclusionRecord(), exclusionRecord('x-new')] });
    const page = await client().fetch({ kind: 'At', at: AT, limit: 4, excluded: ['x-sidecar'] });
    expect(asked().map((request) => request.excluded)).toEqual([['x-sidecar'], ['x-sidecar']]);
    expect(page.excluded).toEqual([exclusion(), exclusion(), exclusion('x-new')]);
  });

  it('anchors at the first line with no line before the moment', async () => {
    respond = (request) => (request.pageFrom === 'Last' ? answerOf([]) : answerOf([record(5)]));
    expect((await client().fetch({ kind: 'At', at: AT, limit: 4 })).anchor).toBe(0);
  });

  it('lands more lines at the moment than the limit in order, holding none twice', async () => {
    // A log with one line before the moment and three at it, read as Local-Server would.
    const log = [record(4), record(5, 'app', AT), record(6, 'app', AT), record(7, 'app', AT)];
    respond = (request) => {
      const size = request.pageSize as number;
      if (request.pageFrom === 'Last') {
        return answerOf(log.filter((r) => compareTimestamps(r.timestamp, request.until as string) <= 0).slice(-size));
      }
      return answerOf(log.filter((r) => compareTimestamps(r.timestamp, request.since as string) >= 0).slice(0, size));
    };
    const page = await client().fetch({ kind: 'At', at: AT, limit: 2 });
    expect(page.lines.map((l) => l.cursor)).toEqual(['c4', 'c5', 'c6']);
    expect(page.anchor).toBe(1);
  });

  it('fails when either half fails', async () => {
    respond = (request) => (request.pageFrom === 'Last' ? { errors: [{ message: 'too-many' }] } : answerOf([]));
    await expect(client().fetch({ kind: 'At', at: AT, limit: 4 })).rejects.toThrow('too-many');
  });
});

describe('follow', () => {
  it('sends the cursor, `seen` and the exclusions as they came, handing on lines, notices and the end with its code', async () => {
    const logs = client();
    const frames: TailFrame[] = [];
    logs.tail(
      'f1',
      ['c1'],
      () => ['x-db'],
      (f) => frames.push(f),
      failed,
    );
    await flush();
    expect(dialed()).toEqual([{ id: 'cluster-1', request: { cursor: 'f1', seen: ['c1'], excluded: ['x-db'] } }]);

    push({ type: 'open' });
    frame({ __typename: 'LogsTailFrame', type: 'Line', record: record(3), notice: null, ended: null });
    frame({ type: 'Notice', record: null, notice: { code: 'stream-skipped', message: 'db: gone' }, ended: null });
    frame({ type: 'Ended', record: null, notice: null, ended: { code: 'scope-gone', message: 'the pod was deleted' } });
    expect(frames).toEqual([
      { kind: 'Line', line: line(3) },
      { kind: 'Notice', notice: { code: 'stream-skipped', message: 'db: gone' } },
      { kind: 'Ended', code: 'scope-gone', reason: 'the pod was deleted' },
    ]);
  });

  it('hands on the exclusion a notice carries, and reconnects with it beside the view’s as they stand (G32)', async () => {
    vi.useFakeTimers();
    const frames: TailFrame[] = [];
    const view = ['x-db'];
    const stop = client().tail(
      'f1',
      [],
      () => view,
      (f) => frames.push(f),
      failed,
    );
    await flush();
    push({ type: 'open' });
    const message = 'prod/webapp-1/sidecar: the node answered 503';
    frame({
      type: 'Notice',
      record: null,
      notice: { code: 'stream-excluded', message, exclusion: exclusionRecord() },
      ended: null,
    });
    expect(frames).toEqual([{ kind: 'Notice', notice: { code: 'stream-excluded', message, exclusion: exclusion() } }]);
    // A page the view read meanwhile excluded another instance. The view has not taken the notice's.
    view.push('x-cache');

    push({
      type: 'next',
      payload: { errors: [{ message: 'tailer lost' }], extensions: { subscriptionFailed: 'stream' } },
    });
    await vi.advanceTimersByTimeAsync(1_000);
    expect(dialed().at(-1)).toEqual({
      id: 'cluster-1',
      request: { cursor: 'f1', seen: [], excluded: ['x-db', 'x-cache', 'x-sidecar'] },
    });
    stop();
  });

  it('reconnects a watch that died with the `seen` given, then the newest line it handed on of each instance (G43)', async () => {
    vi.useFakeTimers();
    const stop = client().tail('f1', ['s-app', 's-db'], noExclusions, () => {}, failed);
    await flush();
    push({ type: 'open' });
    frame({ type: 'Line', record: record(4), notice: null, ended: null });
    frame({ type: 'Line', record: record(5, 'sidecar'), notice: null, ended: null });
    frame({ type: 'Line', record: record(6), notice: null, ended: null });
    // The container restarted: its new instance keeps a line of its own beside the earlier one's.
    const restarted = record(7);
    frame({
      type: 'Line',
      record: { ...restarted, stream: { ...restarted.stream, instance: 'containerd://app-2' } },
      notice: null,
      ended: null,
    });

    // A watch that dies once open is the exchange's to reconnect, not a failed follow.
    push({
      type: 'next',
      payload: { errors: [{ message: 'tailer lost' }], extensions: { subscriptionFailed: 'stream' } },
    });
    await vi.advanceTimersByTimeAsync(1_000);
    expect(dialed().at(-1)).toEqual({
      id: 'cluster-1',
      request: { cursor: 'f1', seen: ['s-app', 's-db', 'c6', 'c5', 'c7'], excluded: [] },
    });
    expect(failed).not.toHaveBeenCalled();
    stop();
  });

  it('never follows again after `Ended`', async () => {
    vi.useFakeTimers();
    client().tail('f1', [], noExclusions, () => {}, failed);
    await flush();
    push({ type: 'open' });
    frame({ type: 'Ended', record: null, notice: null, ended: { code: 'scope-gone', message: 'gone' } });
    push({ type: 'complete' });
    await vi.advanceTimersByTimeAsync(60_000);
    expect(dialed()).toHaveLength(1);
    expect(invokeMock).toHaveBeenCalledWith('graphql_unsubscribe', { id: 1 });
  });

  it('fails a follow the server could not open, in its words, and never follows again', async () => {
    vi.useFakeTimers();
    const frames: TailFrame[] = [];
    client().tail('f1', [], noExclusions, (f) => frames.push(f), failed);
    await flush();
    push({ type: 'open' });
    push({
      type: 'next',
      payload: {
        data: null,
        errors: [{ message: 'the cluster has no cache' }],
        extensions: { subscriptionFailed: 'open' },
      },
    });
    push({ type: 'complete' });
    await vi.advanceTimersByTimeAsync(60_000);

    expect(failed).toHaveBeenCalledOnce();
    expect(failed.mock.calls[0][0]).toEqual(new Error('the cluster has no cache'));
    expect(frames).toEqual([]);
    expect(dialed()).toHaveLength(1);
  });

  // urql folds an errors-only result into the last one, so a failed reopen delivered
  // through the sink would hand the last line on again.
  it('fails a follow whose reconnect could not open, without handing a line on twice', async () => {
    vi.useFakeTimers();
    const frames: TailFrame[] = [];
    client().tail('f1', [], noExclusions, (f) => frames.push(f), failed);
    await flush();
    push({ type: 'open' });
    frame({ type: 'Line', record: record(4), notice: null, ended: null });
    push({
      type: 'next',
      payload: { errors: [{ message: 'tailer lost' }], extensions: { subscriptionFailed: 'stream' } },
    });
    await vi.advanceTimersByTimeAsync(1_000);
    expect(dialed()).toHaveLength(2);

    push({ type: 'open' });
    push({
      type: 'next',
      payload: {
        data: null,
        errors: [{ message: 'read again without the cursor' }],
        extensions: { subscriptionFailed: 'open' },
      },
    });
    await vi.advanceTimersByTimeAsync(60_000);

    expect(frames).toEqual([{ kind: 'Line', line: line(4) }]);
    expect(failed).toHaveBeenCalledOnce();
    expect(failed.mock.calls[0][0]).toEqual(new Error('read again without the cursor'));
    expect(dialed()).toHaveLength(2);
  });

  // urql would share one stream between two tails of the same variables, and with it the
  // first one's `onOpenFailed`: the other would never learn its tail ended.
  it('gives two follows from one cursor a stream each, and fails each that the server refuses', async () => {
    const other = vi.fn();
    // One client: urql shares an operation only within a client.
    const logs = client();
    logs.tail('f1', [], noExclusions, () => {}, failed);
    logs.tail('f1', [], noExclusions, () => {}, other);
    await flush();
    expect(dialed()).toHaveLength(2);

    const refused = JSON.stringify({
      type: 'next',
      payload: {
        data: null,
        errors: [{ message: 'read again without the cursor' }],
        extensions: { subscriptionFailed: 'open' },
      },
    });
    channels.forEach((channel) => channel.onmessage!(refused));
    expect(failed).toHaveBeenCalledOnce();
    expect(other).toHaveBeenCalledOnce();
  });

  // A field error nulls the frame: no line to hand on, and no end of the follow.
  it('hands on nothing for a frame that carries no data', async () => {
    const frames: TailFrame[] = [];
    client().tail('f1', [], noExclusions, (f) => frames.push(f), failed);
    await flush();
    push({ type: 'open' });
    push({ type: 'next', payload: { data: null, errors: [{ message: 'place unavailable' }] } });
    frame({ type: 'Line', record: record(4), notice: null, ended: null });

    expect(frames).toEqual([{ kind: 'Line', line: line(4) }]);
    expect(failed).not.toHaveBeenCalled();
  });

  // A field error nulls a Notice's notice or an Ended's ended, and the frame still has its type.
  it('hands on nothing for a Notice with no notice, and ends with no code or reason for an Ended with none', async () => {
    const frames: TailFrame[] = [];
    client().tail('f1', [], noExclusions, (f) => frames.push(f), failed);
    await flush();
    push({ type: 'open' });
    frame({ type: 'Notice', record: null, notice: null, ended: null });
    frame({ type: 'Ended', record: null, notice: null, ended: null });

    expect(frames).toEqual([{ kind: 'Ended', code: '', reason: '' }]);
  });

  it('stops the subscription when the follow is stopped', async () => {
    const frames: TailFrame[] = [];
    const stop = client().tail('f1', [], noExclusions, (f) => frames.push(f), failed);
    await flush();
    stop();
    expect(invokeMock).toHaveBeenCalledWith('graphql_unsubscribe', { id: 1 });
    frame({ type: 'Line', record: record(5), notice: null, ended: null });
    expect(frames).toEqual([]);
  });
});
