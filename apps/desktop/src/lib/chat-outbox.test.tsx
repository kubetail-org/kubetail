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

import { act, renderHook } from '@testing-library/react';
import type { ReactNode } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { LogsViewSnapshotInput } from '@/gql/graphql';

import type { Attachment, Switches } from './chat-outbox';
import type { DashboardSend } from './dashboard-view';
import type { ModelPick } from './models';

const { sendMock } = vi.hoisted(() => ({ sendMock: vi.fn() }));
vi.mock('urql', () => ({ useMutation: () => [{}, sendMock] }));
vi.mock('@/gql', () => ({ graphql: () => ({}) }));

const { ChatOutboxProvider, outboxKey, useAppendChatDraft, useChatOutbox } = await import('./chat-outbox');

const accepted = () => ({
  data: { chatSend: { id: 'm2', chatID: 'c1', seq: 2, commitRevision: 2, status: 'Streaming' } },
});
const refused = (code: string) => ({ error: { graphQLErrors: [{ extensions: { code } }] } });
const dropped = () => ({ error: { networkError: new Error('unreachable'), graphQLErrors: [] } });
const resent = () => ({
  data: { chatResend: { id: 'm3', chatID: 'c1', seq: 1, commitRevision: 3, status: 'Streaming' } },
});

const wrapper = ({ children }: { children: ReactNode }) => <ChatOutboxProvider>{children}</ChatOutboxProvider>;

type Mode = 'chat' | 'dashboard';

type Pick = ModelPick;

/** What the composer seeds an entry with: the chat's last answer, or the catalog's first model. */
const seeded: Pick = { model: { providerID: 'fake', id: 'fake' }, effort: 'high' };

// Opens a Reload or Edit's dialog on q1, as the transcript does, and sends it.
const resendFrom = async (
  result: { current: ReturnType<typeof useChatOutbox> },
  edit: boolean,
  attachments?: Attachment[],
) => {
  act(() => result.current.openRewind('q1', edit, 'what is a node?'));
  await act(async () => {
    await result.current.resend(seeded, OFF, attachments);
  });
};

// Rerender with another chat, or another cluster, to read what that entry does; the
// provider stays.
const renderOutbox = (
  chatID: string | null = 'c1',
  mode: Mode = 'chat',
  clusterID: string | undefined = '1',
  // Null is "the composer has nothing to seed with": an explicit undefined would
  // take the default instead.
  seed: Pick | null = seeded,
) =>
  renderHook(
    ([m, id, cluster, pick]: [Mode, string | null, string | undefined, Pick | null]) =>
      useChatOutbox(m, id, cluster, pick ?? undefined),
    { wrapper, initialProps: [mode, chatID, clusterID, seed] },
  );

/** The switches as a chat that has not started shows them: sandboxed, with no network. */
const OFF: Switches = { sandboxDisabled: false };

/** A view of the chat with nothing on screen. */
const SNAPSHOT: LogsViewSnapshotInput = {
  callID: 'call-1',
  from: null,
  to: null,
  lines: 0,
  atEnd: false,
  pinnedToEnd: false,
  paused: false,
  selected: [],
  selectedCount: 0,
};

/** A dashboard with a pod open, and the chips that name it. */
const DASHBOARD: DashboardSend = {
  input: {
    view: { page: 'KIND', apiVersion: 'v1', resource: 'pods', namespace: null, status: 'ALL', filter: '' },
    object: { apiVersion: 'v1', resource: 'pods', uid: 'a1b2' },
  },
  view: { label: 'Pods · All namespaces' },
  object: { kind: 'Pod', name: 'web-1' },
};

/** What the user picked in the OS picker. */
const VALUES: Attachment = { kind: 'File', path: '/home/me/values.yaml' };
const CODE: Attachment = { kind: 'Folder', path: '/home/me/code' };

const submit = (result: { current: ReturnType<typeof useChatOutbox> }) =>
  act(async () => {
    await result.current.submit(result.current.pick, OFF);
  });

beforeEach(() => {
  vi.clearAllMocks();
  sendMock.mockResolvedValue(accepted());
});

describe('outboxKey', () => {
  it('gives the unstarted chat a key per mode, and a chat its own id', () => {
    expect(outboxKey('chat', null)).not.toBe(outboxKey('dashboard', null));
    expect(outboxKey('chat', 'c1')).toBe('c1');
    expect(outboxKey('dashboard', 'c1')).toBe('c1');
  });
});

describe('the draft', () => {
  it('starts empty and idle', () => {
    const { result } = renderOutbox();
    expect(result.current.draft).toBe('');
    expect(result.current.send).toEqual({ status: 'idle' });
  });

  it('belongs to one chat', () => {
    const { result, rerender } = renderOutbox();
    act(() => result.current.setDraft('for c1'));

    rerender(['chat', 'c2', '1', seeded]);
    expect(result.current.draft).toBe('');

    rerender(['chat', 'c1', '1', seeded]);
    expect(result.current.draft).toBe('for c1');
  });

  it('moves to another chat, and is joined onto a draft already waiting there', () => {
    const { result, rerender } = renderOutbox(null);
    act(() => result.current.setDraft('what is a pod'));

    rerender(['chat', 'c1', '1', seeded]);
    act(() => result.current.setDraft('and what is a node'));
    act(() => result.current.moveDraft(null));
    expect(result.current.draft).toBe('');

    rerender(['chat', null, '1', seeded]);
    expect(result.current.draft).toBe('what is a pod\n\nand what is a node');
  });

  it('leaves the destination alone when there is nothing to move', () => {
    const { result, rerender } = renderOutbox(null);
    act(() => result.current.setDraft('what is a pod'));

    rerender(['chat', 'c1', '1', seeded]);
    act(() => result.current.moveDraft(null));
    // An entry with nothing typed, such as one whose model was picked, moves nothing either.
    act(() => result.current.setPick(seeded));
    act(() => result.current.moveDraft(null));

    rerender(['chat', null, '1', seeded]);
    expect(result.current.draft).toBe('what is a pod');
  });
});

describe('useAppendChatDraft', () => {
  // The composer and an outside caller over the one provider.
  const renderBoth = () =>
    renderHook(() => ({ outbox: useChatOutbox('chat', null, '1', seeded), append: useAppendChatDraft() }), {
      wrapper,
    });

  it('joins text onto the draft waiting under its key, and sends nothing', () => {
    const { result } = renderBoth();
    act(() => result.current.append('chat', '1', 'first'));
    expect(result.current.outbox.draft).toBe('first');

    act(() => result.current.outbox.setDraft('typed'));
    act(() => result.current.append('chat', '1', 'second'));
    expect(result.current.outbox.draft).toBe('typed\n\nsecond');
    expect(result.current.outbox.send).toEqual({ status: 'idle' });
    expect(sendMock).not.toHaveBeenCalled();
  });

  it('asks for the box until it takes focus', () => {
    const { result } = renderBoth();
    expect(result.current.outbox.focusRequested).toBe(false);
    act(() => result.current.append('chat', '1', ''));
    expect(result.current.outbox.focusRequested).toBe(false);
    act(() => result.current.append('chat', '1', 'first'));
    expect(result.current.outbox.focusRequested).toBe(true);
    act(() => result.current.outbox.clearFocusRequest());
    expect(result.current.outbox.focusRequested).toBe(false);
    expect(result.current.outbox.draft).toBe('first');
  });

  it('leaves the other mode’s draft, and another cluster’s, alone', () => {
    const { result } = renderBoth();
    act(() => result.current.append('dashboard', '1', 'elsewhere'));
    act(() => result.current.append('chat', '2', 'elsewhere'));
    expect(result.current.outbox.draft).toBe('');
  });
});

// The send settles into the entry rather than through whoever started it, so each
// answer Local-Server can give has to say what it leaves behind.
describe('a send', () => {
  it('sends the draft under a fresh request id, in the wire spelling of the mode', async () => {
    const { result } = renderOutbox(null, 'dashboard');
    act(() => result.current.setDraft('hello'));
    await submit(result);

    expect(sendMock).toHaveBeenCalledWith(
      {
        chatID: null,
        mode: 'Dashboard',
        clusterID: '1',
        sandboxDisabled: false,
        networkEnabled: false,
        networkThisTurn: false,
        sandboxDisabledThisTurn: false,
        providerID: seeded.model.providerID,
        modelID: seeded.model.id,
        effort: seeded.effort,
        requestID: expect.any(String),
        content: 'hello',
        snapshot: null,
        permissionMode: null,
        dashboard: null,
        attachments: null,
      },
      expect.anything(),
    );
  });

  // Local-Server refuses a send whose switch differs from the chat's, so the send
  // says which one the user saw.
  it('sends the switch it is handed', async () => {
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await act(async () => {
      await result.current.submit(result.current.pick, { ...OFF, sandboxDisabled: true });
    });
    expect(sendMock.mock.calls[0][0]).toMatchObject({ sandboxDisabled: true });
  });

  // A send runs under its chat's network, and a created chat starts with none.
  // The toggle is the entry's: it rides the send and goes once one is accepted.
  it('sends the toggle and no network, and clears the toggle once accepted', async () => {
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    act(() => result.current.setNetworkThisTurn(true));
    expect(result.current.networkThisTurn).toBe(true);
    await act(async () => {
      await result.current.submit(result.current.pick, OFF);
    });

    expect(sendMock.mock.calls[0][0]).toMatchObject({ networkEnabled: false, networkThisTurn: true });
    expect(result.current.networkThisTurn).toBe(false);
  });

  // The sandbox toggle runs one message's turn outside the sandbox: it rides
  // the send and goes once one is accepted, like the network toggle.
  it('sends the sandbox toggle, and clears it once accepted', async () => {
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    act(() => result.current.setSandboxDisabledThisTurn(true));
    expect(result.current.sandboxDisabledThisTurn).toBe(true);
    await submit(result);

    expect(sendMock.mock.calls[0][0]).toMatchObject({ sandboxDisabledThisTurn: true, networkThisTurn: false });
    expect(result.current.sandboxDisabledThisTurn).toBe(false);
  });

  // Network is the sandbox's, so a turn outside it has no network toggle to
  // send: turning either on turns the other off.
  it('turns the network toggle off when the sandbox toggle goes on, and back', () => {
    const { result } = renderOutbox();
    act(() => result.current.setNetworkThisTurn(true));
    act(() => result.current.setSandboxDisabledThisTurn(true));
    expect(result.current.networkThisTurn).toBe(false);

    act(() => result.current.setNetworkThisTurn(true));
    expect(result.current.sandboxDisabledThisTurn).toBe(false);

    // Turning one off leaves the other.
    act(() => result.current.setSandboxDisabledThisTurn(true));
    act(() => result.current.setNetworkThisTurn(false));
    expect(result.current.sandboxDisabledThisTurn).toBe(true);
    act(() => result.current.setNetworkThisTurn(true));
    act(() => result.current.setSandboxDisabledThisTurn(false));
    expect(result.current.networkThisTurn).toBe(true);
  });

  it('keeps the toggle when a send is refused', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_CHAT_SANDBOX_CHANGED'));
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    act(() => result.current.setNetworkThisTurn(true));
    await submit(result);

    expect(result.current.networkThisTurn).toBe(true);
    expect(result.current.refusal).toEqual({ kind: 'sandbox-changed' });
    expect(result.current.draft).toBe('hello');
  });

  // Local-Server answers neither with a code of its own now: a mode or network
  // set in another window reaches the chat anyway.
  it.each(['KUBETAIL_CHAT_NETWORK_CHANGED', 'KUBETAIL_CHAT_PERMISSION_MODE_CHANGED'])(
    'draws no line of its own for %s',
    async (code) => {
      sendMock.mockResolvedValue(refused(code));
      const { result } = renderOutbox();
      act(() => result.current.setDraft('hello'));
      await submit(result);
      expect(result.current.refusal).toBeNull();
    },
  );

  it('sends the permission mode it is handed', async () => {
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await act(async () => {
      await result.current.submit(result.current.pick, OFF, null, null, {
        permissionMode: 'ReadOnly',
        networkEnabled: false,
      });
    });
    expect(sendMock.mock.calls[0][0]).toMatchObject({ permissionMode: 'ReadOnly' });
  });

  it('sends the network it is handed', async () => {
    const { result } = renderOutbox(null);
    act(() => result.current.setDraft('hello'));
    await act(async () => {
      await result.current.submit(result.current.pick, OFF, null, null, {
        permissionMode: 'Manual',
        networkEnabled: true,
      });
    });
    expect(sendMock.mock.calls[0][0]).toMatchObject({ chatID: null, networkEnabled: true });
  });

  // Network is the sandbox's: on keeps a new chat in it, and leaving takes it.
  it("keeps a new chat's network to the sandbox", () => {
    const { result } = renderOutbox(null);
    act(() => result.current.setNetworkEnabled(true));
    expect(result.current.networkEnabled).toBe(true);
    expect(result.current.sandboxDisabled).toBe(false);

    act(() => result.current.setSandboxDisabled(true));
    expect(result.current.networkEnabled).toBe(false);
    act(() => result.current.setSandboxDisabled(false));
    expect(result.current.networkEnabled).toBe(false);

    act(() => result.current.setNetworkEnabled(true));
    act(() => result.current.setNetworkEnabled(false));
    expect(result.current.networkEnabled).toBe(false);
    expect(result.current.sandboxDisabled).toBe(false);
  });

  it('holds the draft read-only while in flight', async () => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));

    let sending!: Promise<unknown>;
    act(() => {
      sending = result.current.submit(result.current.pick, OFF);
    });
    expect(result.current.send).toMatchObject({ status: 'sending', content: 'hello' });
    expect(result.current.draft).toBe('hello');

    await act(async () => {
      resolve(accepted());
      await sending;
    });
  });

  it('clears the draft once accepted and waits for the row', async () => {
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);

    expect(result.current.draft).toBe('');
    expect(result.current.send).toEqual({ status: 'awaiting', id: 'm2', commitRevision: 2 });
  });

  // The route the created chat opens delivers the row with its snapshot, and the
  // unstarted entry watches no messages that could ever settle an `awaiting`.
  it('resolves to the created chat and leaves the unstarted entry idle', async () => {
    const { result } = renderOutbox(null);
    act(() => result.current.setDraft('hello'));

    let created;
    await act(async () => {
      created = await result.current.submit(result.current.pick, OFF);
    });

    // The cluster rides back with the id, for a caller deciding whether to follow the
    // chat: a send can land after the window has moved to another cluster.
    expect(created).toEqual({ chatID: 'c1', clusterID: '1' });
    expect(result.current.draft).toBe('');
    expect(result.current.send).toEqual({ status: 'idle' });
  });

  it('resolves to nothing when the chat already existed', async () => {
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));

    let created;
    await act(async () => {
      created = await result.current.submit(result.current.pick, OFF);
    });

    expect(created).toBeNull();
  });

  it('keeps the draft and settles when refused', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_CONFLICT'));
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);

    expect(result.current.draft).toBe('hello');
    expect(result.current.send).toEqual({ status: 'idle' });
  });

  // A full chat is the one refusal the composer draws, so it is kept on the
  // entry; every other refusal leaves nothing behind.
  it('keeps a refusal for a full chat on the entry', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_CHAT_CONTEXT_FULL'));
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);

    expect(result.current.draft).toBe('hello');
    expect(result.current.send).toEqual({ status: 'idle' });
    expect(result.current.refusal).toEqual({ kind: 'context-full', model: seeded.model });

    sendMock.mockResolvedValue(refused('KUBETAIL_CONFLICT'));
    await submit(result);
    expect(result.current.refusal).toBeNull();
  });

  // The composer and the dialog draw exactly these, so the banner leaves them out
  // and still shows a send that never arrived and a refusal with no line.
  it('names the refusals it draws in the context of a send and a resend', async () => {
    const drawn = new Set([
      'KUBETAIL_CHAT_CONTEXT_FULL',
      'KUBETAIL_MODEL_UNAVAILABLE',
      'KUBETAIL_MODEL_EFFORT_UNAVAILABLE',
      'KUBETAIL_MODEL_PROVIDER_HAS_NO_MODELS',
      'KUBETAIL_CHAT_SANDBOX_CHANGED',
      'KUBETAIL_CHAT_CLUSTER_DISABLED',
      'KUBETAIL_CHAT_CLUSTER_NOT_IN_KUBECONFIG',
      'KUBETAIL_CHAT_ATTACHMENT_REFUSED',
    ]);
    const sending = renderOutbox().result;
    act(() => sending.current.setDraft('hello'));
    await submit(sending);
    sendMock.mockResolvedValue(resent());
    await resendFrom(renderOutbox().result, false);

    expect(sendMock).toHaveBeenCalledTimes(2);
    for (const [, context] of sendMock.mock.calls) expect(context).toEqual({ ownRefusals: drawn });
  });

  it('keeps a refusal for a changed switch on the entry', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_CHAT_SANDBOX_CHANGED'));
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);

    expect(result.current.draft).toBe('hello');
    expect(result.current.send).toEqual({ status: 'idle' });
    expect(result.current.refusal).toEqual({ kind: 'sandbox-changed' });
  });

  it.each([
    ['KUBETAIL_MODEL_UNAVAILABLE', { kind: 'model-unavailable', model: seeded.model }],
    ['KUBETAIL_MODEL_EFFORT_UNAVAILABLE', { kind: 'effort-unavailable', model: seeded.model, effort: 'high' }],
    ['KUBETAIL_MODEL_PROVIDER_HAS_NO_MODELS', { kind: 'provider-has-no-models', model: seeded.model }],
    ['KUBETAIL_CHAT_CLUSTER_DISABLED', { kind: 'cluster-disabled' }],
    ['KUBETAIL_CHAT_CLUSTER_NOT_IN_KUBECONFIG', { kind: 'cluster-not-in-kubeconfig' }],
  ])('keeps a refusal for %s on the entry, with what the send named', async (code, refusal) => {
    sendMock.mockResolvedValue(refused(code));
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);

    expect(result.current.draft).toBe('hello');
    expect(result.current.send).toEqual({ status: 'idle' });
    expect(result.current.refusal).toEqual(refusal);

    // The next send names the pick as it is then, under a new id.
    const next: Pick = { model: { providerID: 'anthropic', id: 'claude-opus-5' }, effort: 'low' };
    act(() => result.current.setPick(next));
    sendMock.mockResolvedValue(accepted());
    await submit(result);
    expect(sendMock.mock.calls[1][0]).toMatchObject({
      providerID: 'anthropic',
      modelID: 'claude-opus-5',
      effort: 'low',
    });
    expect(sendMock.mock.calls[1][0].requestID).not.toBe(sendMock.mock.calls[0][0].requestID);
    expect(result.current.refusal).toBeNull();
  });

  it('clears the refusal on the next send', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_CHAT_CONTEXT_FULL'));
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);
    expect(result.current.refusal).toEqual({ kind: 'context-full', model: seeded.model });

    sendMock.mockResolvedValue(accepted());
    await submit(result);
    expect(result.current.refusal).toBeNull();
  });

  it('holds a send that got no answer', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);

    expect(result.current.draft).toBe('hello');
    expect(result.current.send).toMatchObject({ status: 'held', content: 'hello' });
  });

  it('sends the snapshot it is handed, and retries a held send with it', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    act(() => result.current.setDraft("what's this?"));
    await act(async () => {
      await result.current.submit(result.current.pick, OFF, SNAPSHOT);
    });
    expect(sendMock.mock.calls[0][0].snapshot).toBe(SNAPSHOT);

    sendMock.mockResolvedValue(accepted());
    await act(async () => {
      await result.current.retry();
    });
    expect(sendMock.mock.calls[1][0].snapshot).toBe(SNAPSHOT);
  });

  it('keeps the dashboard context a send carries while it is in flight', async () => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const { result } = renderOutbox(null, 'dashboard');
    act(() => result.current.setDraft("what's wrong with it?"));
    let done!: Promise<unknown>;
    act(() => {
      done = result.current.submit(result.current.pick, OFF, null, DASHBOARD);
    });
    expect(result.current.send).toMatchObject({ status: 'sending', dashboard: DASHBOARD });
    await act(async () => {
      resolve(accepted());
      await done;
    });
  });

  // The chips the draft left out stay out of the chat it creates, and not the next new one's.
  it('hands the removed chips to the chat a create makes', async () => {
    sendMock.mockResolvedValue(accepted());
    const removed = { views: ['the view'], objects: ['the pod'] };
    const { result, rerender } = renderOutbox(null, 'dashboard');
    act(() => result.current.setRemovedChips(removed));
    act(() => result.current.setDraft("what's wrong with it?"));
    await act(async () => {
      await result.current.submit(result.current.pick, OFF, null, DASHBOARD);
    });
    expect(result.current.removedChips).toEqual({ views: [], objects: [] });

    rerender(['dashboard', 'c1', '1', seeded]);
    expect(result.current.removedChips).toEqual(removed);
  });

  // A lost create's Retry can answer with a chat the user has opened and removed chips in since.
  it("joins the draft's removed chips onto the created chat's own", async () => {
    sendMock.mockResolvedValue(accepted());
    const { result, rerender } = renderOutbox('c1', 'dashboard');
    act(() => result.current.setRemovedChips({ views: [], objects: ['the pod'] }));
    rerender(['dashboard', null, '1', seeded]);
    act(() => result.current.setRemovedChips({ views: ['the view'], objects: ['the pod', 'another pod'] }));
    act(() => result.current.setDraft("what's wrong with it?"));
    await act(async () => {
      await result.current.submit(result.current.pick, OFF, null, DASHBOARD);
    });

    rerender(['dashboard', 'c1', '1', seeded]);
    expect(result.current.removedChips).toEqual({ views: ['the view'], objects: ['the pod', 'another pod'] });
  });

  it('settles a create into nothing once its entry has moved away', async () => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const removed = { views: ['the view'], objects: [] };
    const { result, rerender } = renderOutbox(null, 'dashboard');
    act(() => result.current.setRemovedChips(removed));
    act(() => result.current.setDraft("what's wrong with it?"));
    let sending!: Promise<unknown>;
    act(() => {
      sending = result.current.submit(result.current.pick, OFF, null, DASHBOARD);
    });
    act(() => result.current.moveDraft('c9'));
    let created;
    await act(async () => {
      resolve(accepted());
      created = await sending;
    });

    expect(created).toEqual({ chatID: 'c1', clusterID: '1' });
    expect(result.current.draft).toBe('');
    expect(result.current.send).toEqual({ status: 'idle' });
    rerender(['dashboard', 'c1', '1', seeded]);
    expect(result.current.removedChips).toEqual({ views: [], objects: [] });
    rerender(['dashboard', 'c9', '1', seeded]);
    expect(result.current.draft).toBe("what's wrong with it?");
    expect(result.current.removedChips).toEqual(removed);
  });

  it("joins a deleted chat's removed chips, with its draft, onto the new chat's", () => {
    const { result, rerender } = renderOutbox(null, 'dashboard');
    act(() => result.current.setRemovedChips({ views: [], objects: ['a pod'] }));
    rerender(['dashboard', 'c1', '1', seeded]);
    act(() => {
      result.current.setDraft("what's wrong with it?");
      result.current.setRemovedChips({ views: [], objects: ['the pod'] });
    });
    act(() => result.current.moveDraft(null));

    rerender(['dashboard', null, '1', seeded]);
    expect(result.current.draft).toBe("what's wrong with it?");
    expect(result.current.removedChips).toEqual({ views: [], objects: ['a pod', 'the pod'] });
  });

  // The chips a waiting draft keeps are its user's, for that draft.
  it("leaves the new chat's chips alone when a deleted chat moves no text", () => {
    const { result, rerender } = renderOutbox('c1', 'dashboard');
    act(() => result.current.setRemovedChips({ views: [], objects: ['the pod'] }));
    act(() => result.current.moveDraft(null));

    rerender(['dashboard', null, '1', seeded]);
    expect(result.current.removedChips).toEqual({ views: [], objects: [] });
  });

  it('keeps the dashboard context it is handed while held, retries with it, and Ask again sends none', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox(null, 'dashboard');
    act(() => result.current.setDraft("what's wrong with it?"));
    await act(async () => {
      await result.current.submit(result.current.pick, OFF, null, DASHBOARD);
    });
    expect(sendMock.mock.calls[0][0].dashboard).toBe(DASHBOARD.input);
    expect(result.current.send).toMatchObject({ status: 'held', dashboard: DASHBOARD });

    sendMock.mockResolvedValue(accepted());
    await act(async () => {
      await result.current.retry();
    });
    expect(sendMock.mock.calls[1][0].dashboard).toBe(DASHBOARD.input);

    await act(async () => {
      await result.current.askAgain("what's wrong with it?", seeded, OFF, 'f1');
    });
    expect(sendMock.mock.calls[2][0].dashboard).toBeNull();
  });

  it('attaches what the user picked to the draft, each path once, and detaches it', () => {
    const { result, rerender } = renderOutbox();
    act(() => result.current.attach([VALUES, CODE]));
    act(() => result.current.attach([CODE]));
    expect(result.current.attachments).toEqual([VALUES, CODE]);

    // A path picked again is the kind the host read this time.
    const replaced = { kind: 'Folder' as const, path: VALUES.path };
    act(() => result.current.attach([VALUES, replaced]));
    expect(result.current.attachments).toEqual([replaced, CODE]);
    act(() => result.current.attach([VALUES]));

    act(() => result.current.attach([{ kind: 'File', path: '/home/me/notes.md' }]));
    act(() => result.current.detach(VALUES.path));
    act(() => result.current.detach('/home/me/notes.md'));
    expect(result.current.attachments).toEqual([CODE]);

    rerender(['chat', 'c2', '1', seeded]);
    expect(result.current.attachments).toEqual([]);
  });

  // The attachments are the draft's: the send that carries them takes them, and one
  // attached while it was out stays for the next.
  it('sends the draft with its attachments, and takes those it sent once accepted', async () => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const { result } = renderOutbox();
    act(() => {
      result.current.setDraft('what is in here?');
      result.current.attach([VALUES, CODE]);
    });
    let done!: Promise<unknown>;
    act(() => {
      done = result.current.submit(result.current.pick, OFF);
    });
    expect(sendMock.mock.calls[0][0].attachments).toEqual([VALUES, CODE]);
    expect(result.current.send).toMatchObject({ status: 'sending', attachments: [VALUES, CODE] });

    const later: Attachment = { kind: 'File', path: '/home/me/later.md' };
    act(() => result.current.attach([later]));
    await act(async () => {
      resolve(accepted());
      await done;
    });
    expect(result.current.attachments).toEqual([later]);
  });

  it('keeps the attachments of a refused send on the draft, and names the refused one', async () => {
    sendMock.mockResolvedValue({
      error: {
        graphQLErrors: [
          {
            message: 'This file is never readable in the sandbox.',
            extensions: { code: 'KUBETAIL_CHAT_ATTACHMENT_REFUSED', path: VALUES.path },
          },
        ],
      },
    });
    const { result } = renderOutbox();
    act(() => {
      result.current.setDraft('why?');
      result.current.attach([VALUES]);
    });
    await submit(result);

    expect(result.current.attachments).toEqual([VALUES]);
    expect(result.current.refusal).toEqual({
      kind: 'attachment-refused',
      path: VALUES.path,
      reason: 'This file is never readable in the sandbox.',
    });

    sendMock.mockResolvedValue({
      error: { graphQLErrors: [{ message: 'no', extensions: { code: 'KUBETAIL_CHAT_ATTACHMENT_REFUSED' } }] },
    });
    await submit(result);
    expect(result.current.refusal).toEqual({ kind: 'attachment-refused', path: '', reason: 'no' });
  });

  // The line asks the user to remove the attachment, so removing it ends the
  // line; removing another keeps it, and a refusal of anything else stays.
  it('clears an attachment refusal when its attachment is detached, and no other', async () => {
    const other = { kind: 'File' as const, path: '/home/me/notes.md' };
    sendMock.mockResolvedValue({
      error: {
        graphQLErrors: [{ message: 'no', extensions: { code: 'KUBETAIL_CHAT_ATTACHMENT_REFUSED', path: VALUES.path } }],
      },
    });
    const { result } = renderOutbox();
    act(() => {
      result.current.setDraft('why?');
      result.current.attach([VALUES, other]);
    });
    await submit(result);

    act(() => result.current.detach(other.path));
    expect(result.current.refusal).toMatchObject({ kind: 'attachment-refused', path: VALUES.path });
    act(() => result.current.detach(VALUES.path));
    expect(result.current.refusal).toBeNull();

    sendMock.mockResolvedValue({
      error: { graphQLErrors: [{ message: 'no', extensions: { code: 'KUBETAIL_CHAT_CONTEXT_FULL' } }] },
    });
    act(() => result.current.attach([VALUES]));
    await submit(result);
    act(() => result.current.detach(VALUES.path));
    expect(result.current.refusal).toMatchObject({ kind: 'context-full' });
  });

  // Detaching touches the draft of its own chat alone: another chat's refusal
  // and a refused Reload's, each naming the same path, stay.
  it("leaves another chat's and a Reload's attachment refusal when the draft detaches its path", async () => {
    const refusedPath = {
      error: {
        graphQLErrors: [{ message: 'no', extensions: { code: 'KUBETAIL_CHAT_ATTACHMENT_REFUSED', path: VALUES.path } }],
      },
    };
    const named = { kind: 'attachment-refused', path: VALUES.path, reason: 'no' };
    sendMock.mockResolvedValue(refusedPath);
    const { result, rerender } = renderOutbox();
    act(() => {
      result.current.setDraft('why?');
      result.current.attach([VALUES]);
    });
    await submit(result);
    expect(result.current.refusal).toEqual(named);

    rerender(['chat', 'c2', '1', seeded]);
    act(() => result.current.attach([VALUES]));
    await resendFrom(result, false, [VALUES]);
    expect(result.current.rewind?.refused).toEqual({ refusal: named });

    act(() => result.current.detach(VALUES.path));
    expect(result.current.attachments).toEqual([]);
    expect(result.current.rewind?.refused).toEqual({ refusal: named });

    rerender(['chat', 'c1', '1', seeded]);
    expect(result.current.refusal).toEqual(named);
  });

  it("keeps the attachments while held and retries with them; Ask again and a resend send none of the draft's", async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    act(() => {
      result.current.setDraft('what is in here?');
      result.current.attach([CODE]);
    });
    await submit(result);
    expect(result.current.send).toMatchObject({ status: 'held', attachments: [CODE] });

    sendMock.mockResolvedValue(accepted());
    await act(async () => {
      await result.current.retry();
    });
    expect(sendMock.mock.calls[1][0].attachments).toEqual([CODE]);
    expect(result.current.attachments).toEqual([]);

    act(() => result.current.settle([{ id: 'm2' }], null));
    act(() => result.current.attach([VALUES]));
    await act(async () => {
      await result.current.askAgain('what is in here?', seeded, OFF, 'f1');
    });
    expect(sendMock.mock.calls[2][0].attachments).toBeNull();
    expect(result.current.attachments).toEqual([VALUES]);

    act(() => result.current.settle([{ id: 'm2' }], null));
    sendMock.mockResolvedValue(resent());
    await resendFrom(result, false);
    expect(sendMock.mock.calls[3][0].attachments).toBeNull();
    expect(result.current.attachments).toEqual([VALUES]);
  });

  it("hands a created chat's draft no attachments it sent", async () => {
    const { result, rerender } = renderOutbox(null);
    act(() => {
      result.current.setDraft('what is in here?');
      result.current.attach([CODE]);
    });
    await submit(result);
    expect(result.current.attachments).toEqual([]);
    rerender(['chat', 'c1', '1', seeded]);
    expect(result.current.attachments).toEqual([]);
  });

  // A moved draft is its text: the user picks again for the new chat.
  it("leaves a deleted chat's attachments behind when its draft moves", () => {
    const { result, rerender } = renderOutbox();
    act(() => {
      result.current.setDraft('why?');
      result.current.attach([CODE]);
    });
    act(() => result.current.moveDraft(null));
    rerender(['chat', null, '1', seeded]);
    expect(result.current.draft).toBe('why?');
    expect(result.current.attachments).toEqual([]);
  });

  it("says how many a pick couldn't attach until the draft is sent, and a cancelled pick changes nothing", async () => {
    const { result } = renderOutbox();
    act(() => result.current.attach([], 0));
    expect(result.current.dropped).toBe(0);
    act(() => result.current.attach([VALUES], 2));
    expect(result.current.dropped).toBe(2);
    act(() => result.current.attach([], 0));
    expect(result.current.dropped).toBe(0);
    act(() => result.current.attach([], 1));
    expect(result.current.dropped).toBe(1);

    act(() => result.current.setDraft('what is in here?'));
    await submit(result);
    expect(result.current.dropped).toBe(0);
  });

  it('leaves the outbox as it is when there is nothing to detach', () => {
    const { result } = renderOutbox();
    const before = result.current.attachments;
    act(() => result.current.detach(VALUES.path));
    expect(result.current.attachments).toBe(before);
    act(() => result.current.attach([CODE]));
    const attached = result.current.attachments;
    act(() => result.current.detach(VALUES.path));
    expect(result.current.attachments).toBe(attached);
  });

  it('moves nothing from a chat whose draft has no text and attaches nothing', () => {
    const { result, rerender } = renderOutbox(null);
    act(() => result.current.attach([VALUES]));
    rerender(['chat', 'c1', '1', seeded]);
    act(() => result.current.moveDraft(null));
    rerender(['chat', null, '1', seeded]);
    expect(result.current.attachments).toEqual([VALUES]);
  });

  // Committed-but-lost is answered by the request id alone, so the retry goes back
  // under the id the first attempt used.
  it('retries a held send unchanged', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);

    sendMock.mockResolvedValue(accepted());
    await act(async () => {
      await result.current.retry();
    });

    expect(sendMock.mock.calls[1][0]).toEqual(sendMock.mock.calls[0][0]);
    expect(result.current.send).toEqual({ status: 'awaiting', id: 'm2', commitRevision: 2 });
  });

  it('mints a fresh id for the submit after a refused retry', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);

    sendMock.mockResolvedValue(refused('KUBETAIL_VALIDATION_ERROR'));
    await act(async () => {
      await result.current.retry();
    });
    expect(result.current.send).toEqual({ status: 'idle' });

    sendMock.mockResolvedValue(accepted());
    await submit(result);
    expect(sendMock.mock.calls[2][0].requestID).not.toBe(sendMock.mock.calls[0][0].requestID);
  });

  // A retry can race its own first attempt, still running in Local-Server: the
  // conflict says nothing about whether that attempt commits, so the send stays
  // held, and the next Retry, under the same id, finds its answer.
  it('keeps a retry refused as a conflict held', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);

    sendMock.mockResolvedValue(refused('KUBETAIL_CONFLICT'));
    await act(async () => {
      await result.current.retry();
    });
    expect(result.current.send).toMatchObject({ status: 'held', content: 'hello' });

    sendMock.mockResolvedValue(accepted());
    await act(async () => {
      await result.current.retry();
    });
    expect(sendMock.mock.calls[2][0].requestID).toBe(sendMock.mock.calls[0][0].requestID);
    expect(result.current.send).toEqual({ status: 'awaiting', id: 'm2', commitRevision: 2 });
  });

  // A first attempt refused as a conflict committed nothing under its id.
  it('settles a first attempt refused as a conflict', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_CONFLICT'));
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);
    expect(result.current.send).toEqual({ status: 'idle' });
  });

  it('retries nothing when nothing is held', async () => {
    const { result } = renderOutbox();

    let created;
    await act(async () => {
      created = await result.current.retry();
    });

    expect(created).toBeNull();
    expect(sendMock).not.toHaveBeenCalled();
  });

  // A clear while held is the draft's: Discard shows it, and Retry still
  // resends what it held.
  it("clears the draft's toggle under a held send", async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    act(() => result.current.setSandboxDisabledThisTurn(true));
    await submit(result);
    act(() => result.current.setSandboxDisabledThisTurn(false));

    act(() => result.current.discard());
    expect(result.current.sandboxDisabledThisTurn).toBe(false);
  });

  it('returns a discarded send to an ordinary draft', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);

    act(() => result.current.discard());
    expect(result.current.send).toEqual({ status: 'idle' });
    expect(result.current.draft).toBe('hello');
  });

  // The whole reason the entries live above the routes.
  it('settles into its own entry after the box has moved to another chat', async () => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const { result, rerender } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    act(() => {
      void result.current.submit(result.current.pick, OFF);
    });

    rerender(['chat', 'c2', '1', seeded]);
    await act(async () => {
      resolve(accepted());
    });

    rerender(['chat', 'c1', '1', seeded]);
    expect(result.current.draft).toBe('');
    expect(result.current.send).toEqual({ status: 'awaiting', id: 'm2', commitRevision: 2 });
  });

  // The composer is disabled without a cluster, so this is the guard behind it
  // rather than a path a user reaches.
  it('sends nothing for a new chat with no cluster to file it under', async () => {
    // Its own render: `renderOutbox` defaults the cluster, and absent is the case.
    // Seeded, so the missing cluster alone is what holds the send.
    const { result } = renderHook(() => useChatOutbox('chat', null, undefined, seeded), { wrapper });
    expect(result.current.pick).toEqual(seeded);
    act(() => result.current.setDraft('hello'));

    let created;
    await act(async () => {
      created = await result.current.submit(result.current.pick, OFF);
    });

    expect(created).toBeNull();
    expect(sendMock).not.toHaveBeenCalled();
    expect(result.current.send).toEqual({ status: 'idle' });
    expect(result.current.draft).toBe('hello');
  });

  // A window that moves to another cluster finds that cluster's own entry, so
  // neither the draft nor a held send can go out under it.
  it('keeps the draft and held send of a chat not yet started on its cluster', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result, rerender } = renderOutbox(null, 'chat', '1');
    act(() => result.current.setDraft('hello'));
    await submit(result);

    rerender(['chat', null, '2', seeded]);
    expect(result.current.draft).toBe('');
    expect(result.current.send).toEqual({ status: 'idle' });

    rerender(['chat', null, '1', seeded]);
    expect(result.current.draft).toBe('hello');
    expect(result.current.send.status).toBe('held');
    sendMock.mockResolvedValue(accepted());
    let created;
    await act(async () => {
      created = await result.current.retry();
    });

    expect(sendMock.mock.calls[1][0]).toEqual(sendMock.mock.calls[0][0]);
    expect(sendMock.mock.calls[1][0].clusterID).toBe('1');
    expect(created).toEqual({ chatID: 'c1', clusterID: '1' });
  });

  it.each(['chat', 'dashboard'] as const)('keeps a new %s chat’s pick on its cluster', (mode) => {
    const picked = { model: { providerID: 'anthropic', id: 'claude-opus-5' }, effort: 'low' };
    const { result, rerender } = renderOutbox(null, mode, '1');
    act(() => result.current.setPick(picked));

    rerender([mode, null, '2', seeded]);
    expect(result.current.pick).toEqual(seeded);
    rerender([mode, null, '1', seeded]);
    expect(result.current.pick).toEqual(picked);
  });

  // The pick is the entry's, so it survives the composer unmounting — and a chat
  // that has not been picked for takes what the composer seeds it with.
  it('sends the seed until the entry is picked for', async () => {
    const { result } = renderOutbox();
    expect(result.current.pick).toEqual(seeded);

    act(() => result.current.setPick({ model: { providerID: 'anthropic', id: 'claude-opus-5' }, effort: 'low' }));
    act(() => result.current.setDraft('hello'));
    await submit(result);

    expect(sendMock.mock.calls[0][0]).toMatchObject({
      providerID: 'anthropic',
      modelID: 'claude-opus-5',
      effort: 'low',
    });
  });

  describe("a new chat's seed under a draft", () => {
    const other: Pick = { model: { providerID: 'anthropic', id: 'claude-opus-5' }, effort: 'low' };
    const mine: Pick = { model: { providerID: 'openai', id: 'gpt-6' }, effort: '' };

    it('is pinned by the first keystroke, and the draft runs on it', async () => {
      const { result, rerender } = renderOutbox(null);
      act(() => result.current.setDraft('h'));
      rerender(['chat', null, '1', other]);

      expect(result.current.pick).toEqual(seeded);
      await submit(result);
      expect(sendMock.mock.calls[0][0]).toMatchObject({ providerID: 'fake', modelID: 'fake', effort: 'high' });
    });

    it('follows the seed again once the draft is erased', () => {
      const { result, rerender } = renderOutbox(null);
      act(() => result.current.setDraft('h'));
      act(() => result.current.setDraft(''));
      rerender(['chat', null, '1', other]);

      expect(result.current.pick).toEqual(other);
    });

    it('follows the seed again once an accepted send empties the draft', async () => {
      const { result, rerender } = renderOutbox(null);
      act(() => result.current.setDraft('hello'));
      await submit(result);
      rerender(['chat', null, '1', other]);

      expect(result.current.pick).toEqual(other);
    });

    it('stays pinned while text joined during the send is left', async () => {
      const { result, rerender } = renderOutbox(null);
      act(() => result.current.setDraft('hello'));
      let resolve!: (value: unknown) => void;
      sendMock.mockReturnValue(
        new Promise((r) => {
          resolve = r;
        }),
      );
      const sending = act(async () => {
        await result.current.submit(result.current.pick, OFF);
      });
      // Text joined onto the draft in flight, as moveDraft joins it.
      act(() => result.current.setDraft('hello\n\nmore'));
      resolve(accepted());
      await sending;
      rerender(['chat', null, '1', other]);

      expect(result.current.draft).toBe('more');
      expect(result.current.pick).toEqual(seeded);
    });

    it('is pinned by text joined from outside', () => {
      const { result, rerender } = renderHook(
        ({ seed }: { seed: Pick }) => ({
          append: useAppendChatDraft(),
          outbox: useChatOutbox('chat', null, '1', seed),
        }),
        { wrapper, initialProps: { seed: seeded } },
      );
      act(() => result.current.append('chat', '1', 'look at this'));
      rerender({ seed: other });
      expect(result.current.outbox.pick).toEqual(seeded);
    });

    it('keeps a pick the user made, through an erase and a send', async () => {
      const { result, rerender } = renderOutbox(null);
      act(() => result.current.setDraft('h'));
      act(() => result.current.setPick(mine));
      act(() => result.current.setDraft(''));
      rerender(['chat', null, '1', other]);
      expect(result.current.pick).toEqual(mine);

      act(() => result.current.setDraft('hello'));
      await submit(result);
      expect(result.current.pick).toEqual(mine);
    });
  });

  it('belongs to one chat, like the draft', () => {
    const { result, rerender } = renderOutbox();
    act(() => result.current.setPick({ model: { providerID: 'anthropic', id: 'claude-opus-5' }, effort: 'low' }));

    rerender(['chat', 'c2', '1', seeded]);
    expect(result.current.pick).toEqual(seeded);
  });

  // A send with no model names nothing for Local-Server to refuse: the outbox
  // refuses it itself, and the composer lets it through only once the catalog
  // has answered empty.
  it('sends nothing with no pick, and lands no-model', async () => {
    const { result } = renderOutbox('c1', 'chat', '1', null);
    act(() => result.current.setDraft('hello'));
    await submit(result);

    expect(sendMock).not.toHaveBeenCalled();
    expect(result.current.draft).toBe('hello');
    expect(result.current.send).toEqual({ status: 'idle' });
    expect(result.current.refusal).toEqual({ kind: 'no-model' });
  });

  // A retry is the same send, so it runs what the user sent — not what the select
  // has moved to since.
  it('retries a held send with the pick it was held with', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);

    act(() => result.current.setPick({ model: { providerID: 'anthropic', id: 'claude-opus-5' }, effort: 'low' }));
    sendMock.mockResolvedValue(accepted());
    await act(async () => {
      await result.current.retry();
    });

    expect(sendMock.mock.calls[1][0]).toEqual(sendMock.mock.calls[0][0]);
  });

  // A retry is the same send, so it says what the user saw when they sent it.
  it('retries a held send with the switch it was held with', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await act(async () => {
      await result.current.submit(result.current.pick, { ...OFF, sandboxDisabled: true });
    });

    sendMock.mockResolvedValue(accepted());
    await act(async () => {
      await result.current.retry();
    });
    expect(sendMock.mock.calls[1][0]).toMatchObject({ sandboxDisabled: true });
  });

  // A held send keeps the switches and the toggle it left with, and its retry
  // sends them as held.
  it('retries a held send with the toggle it was held with', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    act(() => result.current.setNetworkThisTurn(true));
    await act(async () => {
      await result.current.submit(result.current.pick, OFF);
    });
    expect(result.current.networkThisTurn).toBe(true);
    act(() => result.current.setNetworkThisTurn(false));
    expect(result.current.networkThisTurn).toBe(true);

    sendMock.mockResolvedValue(accepted());
    await act(async () => {
      await result.current.retry();
    });
    expect(sendMock.mock.calls[1][0]).toMatchObject({ networkThisTurn: true });
  });

  it('retries a held send with the sandbox toggle it was held with', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    act(() => result.current.setSandboxDisabledThisTurn(true));
    await submit(result);
    expect(result.current.sandboxDisabledThisTurn).toBe(true);
    // The held send's toggle is what Retry resends, so it stays shown.
    act(() => result.current.setSandboxDisabledThisTurn(false));
    expect(result.current.sandboxDisabledThisTurn).toBe(true);

    sendMock.mockResolvedValue(accepted());
    await act(async () => {
      await result.current.retry();
    });
    expect(sendMock.mock.calls[1][0]).toMatchObject({ sandboxDisabledThisTurn: true });
  });

  // An accepted send stays closed until its row reaches the watch; whoever watches
  // the messages settles it, and the entry is idle again for the next thing the
  // window wants to send — Ask again included.
  it('settles once the row it is awaiting arrives', async () => {
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);
    expect(result.current.send).toEqual({ status: 'awaiting', id: 'm2', commitRevision: 2 });

    // An earlier row is not the row this send is waiting for.
    act(() => result.current.settle([{ id: 'm1' }], null));
    expect(result.current.send).toEqual({ status: 'awaiting', id: 'm2', commitRevision: 2 });

    act(() => result.current.settle([{ id: 'm1' }, { id: 'm2' }], null));
    expect(result.current.send).toEqual({ status: 'idle' });

    await act(async () => {
      await result.current.askAgain('what is a pod?', seeded, OFF, 'f1');
    });
    expect(sendMock).toHaveBeenCalledTimes(2);
  });

  // Another window can delete the answer before this one sees it: a read at or past
  // the answer's commit that lacks it settles the send. One before it, or a fold with
  // no revision, does not.
  it("settles at the answer's commit revision, and at none below it", async () => {
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);

    act(() => result.current.settle([{ id: 'm1' }], null));
    expect(result.current.send).toEqual({ status: 'awaiting', id: 'm2', commitRevision: 2 });
    act(() => result.current.settle([{ id: 'm1' }], 1));
    expect(result.current.send).toEqual({ status: 'awaiting', id: 'm2', commitRevision: 2 });

    act(() => result.current.settle([{ id: 'm1' }], 2));
    expect(result.current.send).toEqual({ status: 'idle' });
  });

  it("settles at a revision past the answer's commit", async () => {
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);

    act(() => result.current.settle([], 5));
    expect(result.current.send).toEqual({ status: 'idle' });
  });

  it('settles nothing that is not awaiting', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    await submit(result);

    act(() => result.current.settle([{ id: 'm2' }], null));
    expect(result.current.send).toMatchObject({ status: 'held' });
  });

  // Ask again is the user asking twice — a fresh send, not the held send's retry.
  it('asks the failed question again under a new id, with the pick it names', async () => {
    const { result } = renderOutbox();
    act(() => result.current.setDraft('a follow-up I have not sent'));

    await act(async () => {
      await result.current.askAgain('what is a pod?', seeded, OFF, 'f1');
    });

    expect(sendMock).toHaveBeenCalledWith(
      {
        chatID: 'c1',
        mode: 'Chat',
        clusterID: '1',
        sandboxDisabled: false,
        networkEnabled: false,
        networkThisTurn: false,
        sandboxDisabledThisTurn: false,
        providerID: seeded.model.providerID,
        modelID: seeded.model.id,
        effort: seeded.effort,
        requestID: expect.any(String),
        content: 'what is a pod?',
        snapshot: null,
        permissionMode: null,
        dashboard: null,
        attachments: null,
      },
      expect.anything(),
    );
    // What submit sends is the draft; what this sends came off the failed row, so
    // clearing would take a follow-up the user typed and never sent.
    expect(result.current.draft).toBe('a follow-up I have not sent');
  });

  it("rides the entry's one send, so a second is refused while the first is not settled", async () => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const { result } = renderOutbox();
    const pick: Pick = seeded;

    act(() => {
      void result.current.askAgain('what is a pod?', pick, OFF, 'f1');
    });
    expect(result.current.send.status).toBe('sending');

    await act(async () => {
      await result.current.askAgain('what is a pod?', pick, OFF, 'f1');
    });
    expect(sendMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      resolve(accepted());
    });
  });

  // The toggle is the draft's: Ask again neither sends it nor clears it, so a
  // follow-up the user set it for still goes out with it.
  it('asks again without the toggle and leaves it on', async () => {
    const { result } = renderOutbox();
    act(() => result.current.setNetworkThisTurn(true));

    await act(async () => {
      await result.current.askAgain('what is a pod?', seeded, OFF, 'f1');
    });

    expect(sendMock.mock.calls[0][0]).toMatchObject({ networkThisTurn: false });
    expect(result.current.networkThisTurn).toBe(true);
  });

  // A create that is not the draft's leaves the draft and its toggles.
  it('keeps the draft when an ask again creates the chat', async () => {
    sendMock.mockResolvedValue({ data: { chatSend: { id: 'm1', chatID: 'c9', seq: 1, status: 'Streaming' } } });
    const { result } = renderOutbox(null);
    act(() => result.current.setDraft('a follow-up'));
    act(() => result.current.setSandboxDisabledThisTurn(true));

    let created: unknown;
    await act(async () => {
      created = await result.current.askAgain('what is a pod?', seeded, OFF, 'f1');
    });
    expect(created).toEqual({ chatID: 'c9', clusterID: '1' });
    expect(result.current.draft).toBe('a follow-up');
    expect(result.current.sandboxDisabledThisTurn).toBe(true);
  });

  it('asks again without the sandbox toggle and leaves it on', async () => {
    const { result } = renderOutbox();
    act(() => result.current.setSandboxDisabledThisTurn(true));

    await act(async () => {
      await result.current.askAgain('what is a pod?', seeded, OFF, 'f1');
    });

    expect(sendMock.mock.calls[0][0]).toMatchObject({ sandboxDisabledThisTurn: false });
    expect(result.current.sandboxDisabledThisTurn).toBe(true);
  });

  // A held Ask again is still not the draft's send: what it carries came off the
  // failed row, and a follow-up typed since must survive the retry.
  it('retries a held ask again without taking the draft', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();

    await act(async () => {
      await result.current.askAgain('what is a pod?', seeded, OFF, 'f1');
    });
    act(() => result.current.setDraft('a follow-up I have not sent'));
    expect(result.current.send).toMatchObject({ status: 'held', content: 'what is a pod?' });

    sendMock.mockResolvedValue(accepted());
    await act(async () => {
      await result.current.retry();
    });

    expect(result.current.draft).toBe('a follow-up I have not sent');
  });

  // A held Ask again's retry refused is still Ask again's, for the same row.
  it('remembers the failed answer of a held ask again refused on retry', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    await act(async () => {
      await result.current.askAgain('what is a pod?', seeded, OFF, 'f1');
    });

    sendMock.mockResolvedValue(refused('KUBETAIL_CHAT_SANDBOX_CHANGED'));
    await act(async () => {
      await result.current.retry();
    });
    expect(result.current.refusal).toEqual({ kind: 'sandbox-changed' });
    expect(result.current.refusedAskAgain).toEqual({ failedID: 'f1', question: 'what is a pod?' });
  });

  // Reload and Edit ask the chat again from a question: a fresh send under a new
  // id, carrying the pick it names, that rides the entry's one send and leaves the
  // draft alone.
  it('resends from a question under a new id, with the pick it names', async () => {
    sendMock.mockResolvedValue(resent());
    const { result } = renderOutbox();
    act(() => result.current.setDraft('a follow-up I have not sent'));
    act(() => result.current.setNetworkThisTurn(true));

    await resendFrom(result, true);

    expect(sendMock).toHaveBeenCalledWith(
      {
        chatID: 'c1',
        fromID: 'q1',
        sandboxDisabled: false,
        providerID: seeded.model.providerID,
        modelID: seeded.model.id,
        effort: seeded.effort,
        requestID: expect.any(String),
        content: 'what is a node?',
        attachments: null,
      },
      expect.anything(),
    );
    expect(result.current.send).toEqual({ status: 'awaiting', id: 'm3', commitRevision: 3 });
    expect(result.current.draft).toBe('a follow-up I have not sent');
    expect(result.current.networkThisTurn).toBe(true);
  });

  // The rows a resend deleted can still be on screen, and their seqs run past the
  // new answer's, so only the answer's own id settles it.
  it('settles a resend on its answer, not on a deleted row past its place', async () => {
    sendMock.mockResolvedValue(resent());
    const { result } = renderOutbox();
    await resendFrom(result, true);

    act(() => result.current.settle([{ id: 'm1' }, { id: 'm2' }], null));
    expect(result.current.send).toEqual({ status: 'awaiting', id: 'm3', commitRevision: 3 });

    act(() => result.current.settle([{ id: 'q3' }, { id: 'm3' }], null));
    expect(result.current.send).toEqual({ status: 'idle' });
  });

  // Retry names the question's attachments again, so the held send shows them; an Edit sends none.
  it("sends a Reload its question's attachments, keeps them while held, and sends an Edit none", async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    await resendFrom(result, false, [CODE, VALUES]);
    expect(result.current.send).toMatchObject({ status: 'held', fromID: 'q1', attachments: [CODE, VALUES] });
    expect(sendMock.mock.calls[0][0].attachments).toEqual([CODE, VALUES]);
    act(() => result.current.discard());

    await resendFrom(result, true, [CODE, VALUES]);
    expect(result.current.send).toMatchObject({ status: 'held', edit: true, attachments: [] });
    expect(sendMock.mock.calls[1][0].attachments).toBeNull();
  });

  it('retries a held resend as the same resend', async () => {
    sendMock.mockResolvedValue(dropped());
    const { result } = renderOutbox();
    await resendFrom(result, true);
    expect(result.current.send).toMatchObject({ status: 'held', content: 'what is a node?', fromID: 'q1', edit: true });

    sendMock.mockResolvedValue(resent());
    await act(async () => {
      await result.current.retry();
    });

    expect(sendMock.mock.calls[1][0]).toEqual(sendMock.mock.calls[0][0]);
    expect(result.current.send).toEqual({ status: 'awaiting', id: 'm3', commitRevision: 3 });
  });

  // A held resend's dialog closed when it was held, so a refused Retry opens it
  // again, with what it sent and why, and leaves the draft alone.
  it.each([
    ['an Edit', true],
    ['a Reload', false],
  ])("opens the dialog again on %s's refused Retry", async (_, edit) => {
    const { result } = renderOutbox();
    act(() => result.current.setDraft('a follow-up'));
    sendMock.mockResolvedValue(dropped());
    await resendFrom(result, edit);
    expect(result.current.rewind).toBeNull();

    sendMock.mockResolvedValue(refused('KUBETAIL_CHAT_SANDBOX_CHANGED'));
    await act(async () => {
      await result.current.retry();
    });
    expect(result.current.send).toEqual({ status: 'idle' });
    expect(result.current.rewind).toEqual({
      fromID: 'q1',
      edit,
      text: 'what is a node?',
      refused: { refusal: { kind: 'sandbox-changed' } },
    });
    expect(result.current.refusal).toBeNull();
    expect(result.current.draft).toBe('a follow-up');
  });

  // The dialog draws why, and the composer says nothing.
  it('keeps a refused resend in its dialog, with why', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_MODEL_UNAVAILABLE'));
    const { result } = renderOutbox();
    act(() => result.current.openRewind('q1', true, 'what is a node?'));
    act(() => result.current.setRewindText('  what is a pod?  '));
    await act(async () => {
      await result.current.resend(seeded, OFF);
    });

    expect(sendMock).toHaveBeenCalledWith(expect.objectContaining({ content: 'what is a pod?' }), expect.anything());
    expect(result.current.rewind).toEqual({
      fromID: 'q1',
      edit: true,
      text: '  what is a pod?  ',
      refused: { refusal: { kind: 'model-unavailable', model: seeded.model } },
    });
    expect(result.current.refusal).toBeNull();
    expect(result.current.draft).toBe('');

    // A conflict has no line of its own, and is still a refusal.
    sendMock.mockResolvedValue(refused('KUBETAIL_CONFLICT'));
    await act(async () => {
      await result.current.resend(seeded, OFF);
    });
    expect(result.current.rewind?.refused).toEqual({ refusal: null });
  });

  // A dialog closed while its send was out opens again on the refusal, so neither
  // the edit nor the reason is lost.
  it('opens the dialog again when a refusal lands after it closed', async () => {
    let refuse!: (r: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((resolve) => {
        refuse = resolve;
      }),
    );
    const { result } = renderOutbox();
    act(() => result.current.openRewind('q1', true, 'what is a node?'));
    let sending!: Promise<void>;
    act(() => {
      sending = result.current.resend(seeded, OFF);
    });
    expect(result.current.send).toMatchObject({ status: 'sending' });
    act(() => result.current.closeRewind());
    expect(result.current.rewind).toBeNull();

    await act(async () => {
      refuse(refused('KUBETAIL_MODEL_UNAVAILABLE'));
      await sending;
    });
    expect(result.current.rewind).toMatchObject({ fromID: 'q1', text: 'what is a node?', refused: { refusal: {} } });
  });

  // What the user types while the send is out is theirs; the refusal leaves it.
  it('keeps what was typed in the dialog while its refused send was out', async () => {
    let refuse!: (r: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((resolve) => {
        refuse = resolve;
      }),
    );
    const { result } = renderOutbox();
    act(() => result.current.openRewind('q1', true, 'pods in A'));
    let sending!: Promise<void>;
    act(() => {
      sending = result.current.resend(seeded, OFF);
    });
    act(() => result.current.setRewindText('pods in B'));

    await act(async () => {
      refuse(refused('KUBETAIL_MODEL_UNAVAILABLE'));
      await sending;
    });
    expect(result.current.rewind).toMatchObject({ text: 'pods in B', refused: { refusal: {} } });
    expect(sendMock).toHaveBeenCalledWith(expect.objectContaining({ content: 'pods in A' }), expect.anything());
  });

  // An Edit in flight with its dialog closed, a first send or a Retry, is held by
  // nothing else, so a deleted chat hands it on.
  it.each([
    ['its first send', false],
    ['a Retry', true],
  ])('moves an Edit in flight on %s with the draft', async (_, retried) => {
    const { result, rerender } = renderOutbox();
    act(() => result.current.setDraft('a follow-up'));
    if (retried) {
      sendMock.mockResolvedValue(dropped());
      await resendFrom(result, true);
    } else {
      act(() => result.current.openRewind('q1', true, 'what is a node?'));
    }
    sendMock.mockReturnValue(new Promise(() => {}));
    act(() => {
      if (retried) void result.current.retry();
      else void result.current.resend(seeded, OFF);
    });
    act(() => result.current.closeRewind());
    expect(result.current.send).toMatchObject({ status: 'sending', edit: true });

    act(() => result.current.moveDraft(null));
    rerender(['chat', null, '1', seeded]);
    expect(result.current.draft).toBe('a follow-up\n\nwhat is a node?');
  });

  // Typing reaches only an open dialog: with none, the entry is left as it was.
  it('changes no text with no dialog open', () => {
    const { result } = renderOutbox();
    act(() => result.current.setRewindText('stray'));
    expect(result.current.rewind).toBeNull();

    act(() => result.current.setDraft('hello'));
    act(() => result.current.setRewindText('stray'));
    expect(result.current.rewind).toBeNull();
    expect(result.current.draft).toBe('hello');
  });

  it('closes the dialog on an accepted resend, and sends nothing without one open or while busy', async () => {
    sendMock.mockResolvedValue(resent());
    const { result } = renderOutbox();
    await act(async () => {
      await result.current.resend(seeded, OFF);
    });
    expect(sendMock).not.toHaveBeenCalled();

    await resendFrom(result, true);
    expect(result.current.rewind).toBeNull();
    expect(sendMock).toHaveBeenCalledTimes(1);

    await resendFrom(result, true);
    expect(sendMock).toHaveBeenCalledTimes(1);
  });

  // The pane hands a deleted chat's draft on; an Edit's text, held or in its
  // dialog, is as much the user's, while a Reload holds nothing they typed. The
  // dialog goes with the chat, refusal and all.
  it.each([
    ['a held Edit', true, true, 'a follow-up\n\nwhat is a node?'],
    ['a held Reload', false, true, 'a follow-up'],
    ['an open Edit', true, false, 'a follow-up\n\nwhat is a node?'],
    ['an open Reload', false, false, 'a follow-up'],
  ])('moves what %s held with the draft', async (_, edit, held, moved) => {
    const { result, rerender } = renderOutbox();
    act(() => result.current.setDraft('a follow-up'));
    if (held) {
      sendMock.mockResolvedValue(dropped());
      await resendFrom(result, edit);
    } else {
      act(() => result.current.openRewind('q1', edit, 'what is a node?'));
    }

    act(() => result.current.moveDraft(null));
    rerender(['chat', null, '1', seeded]);
    expect(result.current.draft).toBe(moved);
    expect(result.current.rewind).toBeNull();
  });

  // Another chat deleted in this window hands its draft on while the new chat's
  // own send is held, and Retry sends the held text alone.
  it("keeps text joined onto a held send's draft when its Retry is accepted", async () => {
    sendMock.mockResolvedValueOnce(dropped());
    const { result } = renderHook(
      () => ({ chat: useChatOutbox('chat', 'c1', '1', seeded), newChat: useChatOutbox('chat', null, '1', seeded) }),
      { wrapper },
    );
    act(() => result.current.newChat.setDraft('what is a pod'));
    await act(async () => {
      await result.current.newChat.submit(result.current.newChat.pick, OFF);
    });
    act(() => result.current.chat.setDraft('\nand a node'));
    act(() => result.current.chat.moveDraft(null));
    expect(result.current.newChat.draft).toBe('what is a pod\n\n\nand a node');

    await act(async () => {
      await result.current.newChat.retry();
    });
    // The join's separator goes with the sent text; the moved draft's own newline stays.
    expect(result.current.newChat.draft).toBe('\nand a node');
  });

  // Blank lines the moved draft begins with are the user's, not the join's.
  it('keeps a draft moved onto a send in flight, blank lines and all', async () => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const { result } = renderHook(
      () => ({ chat: useChatOutbox('chat', 'c1', '1', seeded), newChat: useChatOutbox('chat', null, '1', seeded) }),
      { wrapper },
    );
    act(() => result.current.newChat.setDraft('hello'));
    act(() => {
      void result.current.newChat.submit(result.current.newChat.pick, OFF);
    });
    act(() => result.current.chat.setDraft('\n\nnext'));
    act(() => result.current.chat.moveDraft(null));
    await act(async () => {
      resolve(accepted());
    });
    expect(result.current.newChat.draft).toBe('\n\nnext');
  });

  // The composer cannot change a draft under a send; this is the guard behind it.
  it.each([
    ['typed past', 'hello there'],
    ['changed', 'goodbye'],
  ])('keeps a draft %s under its send whole', async (_, typed) => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    const { result } = renderOutbox();
    act(() => result.current.setDraft('hello'));
    act(() => {
      void result.current.submit(result.current.pick, OFF);
    });
    act(() => result.current.setDraft(typed));
    await act(async () => {
      resolve(accepted());
    });
    expect(result.current.draft).toBe(typed);
  });

  // A chat deleted in another window takes what it had in flight with it: its
  // draft moves on, and the send's outcome has no entry to land in.
  it.each([
    ['held', dropped()],
    ['refused', refused('KUBETAIL_CHAT_SANDBOX_CHANGED')],
    ['accepted', accepted()],
  ])('drops a send %s after its chat was deleted', async (_, outcome) => {
    let resolve!: (value: unknown) => void;
    sendMock.mockReturnValue(
      new Promise((r) => {
        resolve = r;
      }),
    );
    // The dashboard sends; chat mode's "Start a new one" moves the draft.
    const { result } = renderHook(
      () => ({
        dashboard: useChatOutbox('dashboard', 'c1', '1', seeded),
        chat: useChatOutbox('chat', 'c1', '1', seeded),
        newChat: useChatOutbox('chat', null, '1', seeded),
      }),
      { wrapper },
    );
    act(() => result.current.dashboard.setDraft('hello'));
    act(() => {
      void result.current.dashboard.submit(result.current.dashboard.pick, OFF);
    });

    act(() => result.current.chat.moveDraft(null));
    await act(async () => {
      resolve(outcome);
    });

    expect(result.current.dashboard.send).toEqual({ status: 'idle' });
    expect(result.current.dashboard.draft).toBe('');
    expect(result.current.dashboard.refusal).toBeNull();
    expect(result.current.newChat.draft).toBe('hello');
  });

  // The composer words a refused Ask again apart from a refused draft.
  it('says which failed answer a refused Ask again was for', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_MODEL_UNAVAILABLE'));
    const { result } = renderOutbox();
    await act(async () => {
      await result.current.askAgain('what is a pod?', seeded, OFF, 'f1');
    });
    expect(result.current.refusedAskAgain).toEqual({ failedID: 'f1', question: 'what is a pod?' });

    act(() => result.current.setDraft('hello'));
    await act(async () => {
      await result.current.submit(result.current.pick, OFF);
    });
    expect(result.current.refusedAskAgain).toBeNull();
  });

  // A refusal with no line of its own still says Ask again went nowhere, until the next send.
  it('remembers an Ask again refused with no line, until the next send', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_CONFLICT'));
    const { result } = renderOutbox();
    await act(async () => {
      await result.current.askAgain('what is a pod?', seeded, OFF, 'f1');
    });
    expect(result.current.refusal).toBeNull();
    expect(result.current.refusedAskAgain).toEqual({ failedID: 'f1', question: 'what is a pod?' });

    sendMock.mockReturnValue(new Promise(() => {}));
    act(() => result.current.setDraft('hello'));
    act(() => {
      void result.current.submit(result.current.pick, OFF);
    });
    expect(result.current.refusedAskAgain).toBeNull();
  });

  it('refuses to work outside its provider', () => {
    expect(() => renderHook(() => useChatOutbox('chat', 'c1', '1'))).toThrow(/ChatOutboxProvider/);
    expect(() => renderHook(() => useAppendChatDraft())).toThrow(/ChatOutboxProvider/);
  });
});

// A chat not yet started holds the mode the user picked for it until its first
// send creates the chat with it.
describe("a new chat's permission mode", () => {
  it('follows the cluster until the user picks one', () => {
    const { result } = renderOutbox(null);
    expect(result.current.permissionMode).toBeNull();
    act(() => result.current.setPermissionMode('ReadOnly'));
    expect(result.current.permissionMode).toBe('ReadOnly');
  });

  it('is a pick on the cluster it was made on', () => {
    const { result, rerender } = renderOutbox(null);
    act(() => result.current.setPermissionMode('ReadOnly'));
    rerender(['chat', null, '2', seeded]);
    expect(result.current.permissionMode).toBeNull();
    rerender(['chat', null, '1', seeded]);
    expect(result.current.permissionMode).toBe('ReadOnly');
  });

  it('goes with the send that creates the chat', async () => {
    const { result } = renderOutbox(null);
    act(() => result.current.setPermissionMode('ReadOnly'));
    act(() => result.current.setDraft('hello'));
    await act(async () => {
      await result.current.submit(result.current.pick, OFF, null, null, {
        permissionMode: result.current.permissionMode,
        networkEnabled: false,
      });
    });
    expect(sendMock.mock.calls[0][0]).toMatchObject({ chatID: null, permissionMode: 'ReadOnly' });
    expect(result.current.permissionMode).toBeNull();
  });

  it('stays when the send is refused', async () => {
    sendMock.mockResolvedValue(refused('KUBETAIL_VALIDATION_ERROR'));
    const { result } = renderOutbox(null);
    act(() => result.current.setPermissionMode('ReadOnly'));
    act(() => result.current.setDraft('hello'));
    await submit(result);
    expect(result.current.permissionMode).toBe('ReadOnly');
  });

  it('is picked only on a cluster', () => {
    // renderOutbox takes an explicit undefined cluster for its default.
    const { result } = renderHook(() => useChatOutbox('chat', null), { wrapper });
    act(() => result.current.setPermissionMode('ReadOnly'));
    expect(result.current.permissionMode).toBeNull();
  });
});
