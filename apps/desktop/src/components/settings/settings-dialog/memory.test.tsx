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

import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { type Cluster, displayName } from '@/lib/clusters';
import { SHOWS_OWN_ERROR } from '@/lib/graphql/refusal';
import type { Memory } from '@/lib/memories';
import { clusterRecord } from '@/test-utils';

// The seams: the cluster records, the kubeconfig's contexts (none before the
// records), the memories watch, each scope's stored instructions, urql's mutation
// hook and the clear.
const { state, watched, instructions, instructionsChanged, saveMock, clearMock } = vi.hoisted(() => ({
  state: {
    clusters: null as Cluster[] | null,
    contexts: [] as string[],
    clustersFailed: false,
  },
  watched: { ids: [] as (string | null | undefined)[], memories: [] as unknown[], phase: 'live' },
  instructions: {} as Record<string, string>,
  instructionsChanged: new Set<() => void>(),
  saveMock: vi.fn(),
  clearMock: vi.fn(),
}));
vi.mock('@/lib/clusters', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/clusters')>()),
  useClusters: () => {
    if (state.clustersFailed) return { clusters: null, phase: 'failed' };
    return { clusters: state.clusters, phase: state.clusters === null ? 'connecting' : 'live' };
  },
}));
vi.mock('@/lib/kube-config', () => ({
  useKubeConfig: () => ({
    kubeConfig: state.clusters && { contexts: state.contexts.map((name) => ({ name, clusterID: `id-${name}` })) },
    phase: state.clusters === null ? 'connecting' : 'live',
  }),
}));
vi.mock('@/lib/memories', () => ({
  useMemories: (clusterID: string | null | undefined) => {
    watched.ids.push(clusterID);
    return { memories: watched.memories, phase: watched.phase };
  },
}));
// A store, as urql's cache is: the React compiler memoizes the box's parent, so
// only a store's change redraws it.
const storeInstructions = (scope: string | null, text: string) => {
  instructions[scope ?? ''] = text;
  for (const redraw of instructionsChanged) redraw();
};
vi.mock('@/lib/custom-instructions', async (importOriginal) => {
  const { useSyncExternalStore } = await import('react');
  const subscribe = (redraw: () => void) => {
    instructionsChanged.add(redraw);
    return () => instructionsChanged.delete(redraw);
  };
  return {
    ...(await importOriginal<typeof import('@/lib/custom-instructions')>()),
    useCustomInstructions: (clusterID: string | null) => ({
      text: useSyncExternalStore(subscribe, () => instructions[clusterID ?? ''] ?? ''),
      loadFailed: false,
      save: async () => null,
    }),
  };
});
vi.mock('urql', () => ({ useMutation: () => [{}, saveMock] }));
vi.mock('@/lib/memory-writes', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/memory-writes')>();
  return { ...actual, useMemoryWrites: () => ({ ...actual.useMemoryWrites(), clear: clearMock }) };
});
// The dialog host, naming the cluster Settings was opened on (a chat's Context panel).
const host = vi.hoisted(() => ({ settingsClusterId: null as string | null, notifyClosed: () => {} }));
vi.mock('@/lib/dialog', () => ({ useDialogHost: () => host }));

const { MemorySettings } = await import('./memory');

function cluster(context: string, { present = true, name = '' } = {}): Cluster {
  const c = clusterRecord({ context });
  return {
    ...c,
    spec: { ...c.spec, name },
    status: { ...c.status, source: { kubeconfig: { ...c.status.source.kubeconfig!, isPresent: present } } },
  };
}

const memory = (over: Partial<Memory> = {}): Memory => ({
  id: 'm1',
  clusterID: 'id-prod',
  name: 'pages',
  body: 'Treat its pods as prod.',
  writtenBy: 'Model',
  updatedAt: '2026-09-20T10:00:00Z',
  ...over,
});

beforeEach(() => {
  vi.clearAllMocks();
  for (const scope of Object.keys(instructions)) delete instructions[scope];
  state.clusters = [
    cluster('prod'),
    cluster('dev'),
    cluster('zeta-old', { present: false }),
    cluster('alpha-old', { present: false }),
  ];
  state.clustersFailed = false;
  state.contexts = ['prod', 'dev'];
  watched.ids = [];
  watched.memories = [];
  watched.phase = 'live';
  host.settingsClusterId = null;
  saveMock.mockResolvedValue({ data: { memorySave: { id: 'm9' } } });
  clearMock.mockResolvedValue(null);
});

const trigger = () => screen.getByRole('combobox', { name: 'Applies to' });

async function pick(user: ReturnType<typeof userEvent.setup>, name: string | RegExp) {
  await user.click(trigger());
  await user.click(await screen.findByRole('option', { name }));
}

describe('MemorySettings', () => {
  describe('scope', () => {
    it('applies to every cluster by default', () => {
      render(<MemorySettings />);
      expect(trigger()).toHaveTextContent('Every cluster');
    });

    it('opens on the cluster the dialog was opened on, with its memories', () => {
      host.settingsClusterId = 'id-prod';
      watched.memories = [memory(), memory({ id: 'm2', clusterID: null, name: 'prefs', body: 'Answer briefly.' })];
      render(<MemorySettings />);
      expect(trigger()).toHaveTextContent('prod');
      expect(watched.ids.at(-1)).toBe('id-prod');
      expect(screen.getByText('Treat its pods as prod.')).toBeInTheDocument();
    });

    it('holds the cluster it was opened on while the watches reconnect, never showing every cluster’s instructions', () => {
      host.settingsClusterId = 'id-prod';
      instructions[''] = 'Every cluster’s.';
      const { rerender } = render(<MemorySettings />);
      state.clusters = null;
      rerender(<MemorySettings />);
      expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
      expect(screen.queryByText('Every cluster’s.')).not.toBeInTheDocument();
      expect(screen.getByRole('button', { name: 'Clear memory' })).toBeDisabled();
      state.clusters = [cluster('prod'), cluster('dev')];
      rerender(<MemorySettings />);
      expect(trigger()).toHaveTextContent('prod');
    });

    it('lists every cluster, then the kubeconfig, then the archived by name', async () => {
      const user = userEvent.setup();
      render(<MemorySettings />);
      await user.click(trigger());

      const listbox = await screen.findByRole('listbox');
      expect(
        within(listbox)
          .getAllByRole('option')
          .map((o) => o.textContent),
      ).toEqual(['Every cluster', 'prod', 'dev', 'alpha-old', 'zeta-old']);
      expect(listbox.querySelector('[data-slot="select-separator"]')).toBeInTheDocument();
      const groups = within(listbox).getAllByRole('group');
      expect(groups.map((g) => g.firstChild?.textContent)).toEqual(['Kubeconfig', 'Archived']);
      expect(
        within(groups[1])
          .getAllByRole('option')
          .map((o) => o.textContent),
      ).toEqual(['alpha-old', 'zeta-old']);
    });

    it('leaves out the Archived group when nothing is archived', async () => {
      state.clusters = [cluster('prod')];
      const user = userEvent.setup();
      render(<MemorySettings />);
      await user.click(trigger());

      await screen.findByRole('listbox');
      expect(screen.queryByText('Archived')).toBeNull();
    });

    it('leaves out a context Kubetail has no record for', async () => {
      state.clusters = [cluster('prod')];
      state.contexts = ['prod', 'new'];
      const user = userEvent.setup();
      render(<MemorySettings />);
      await user.click(trigger());

      const listbox = await screen.findByRole('listbox');
      expect(
        within(listbox)
          .getAllByRole('option')
          .map((o) => o.textContent),
      ).toEqual(['Every cluster', 'prod']);
    });

    it('names the picked cluster on the trigger', async () => {
      const user = userEvent.setup();
      render(<MemorySettings />);
      await pick(user, 'alpha-old');
      expect(trigger()).toHaveTextContent('alpha-old');
    });

    // A pick never turns into every cluster, whose instructions a cluster's dialog
    // would then edit and clear.
    it('holds a picked cluster whose record is gone until another is picked', async () => {
      const user = userEvent.setup();
      instructions[''] = 'Every cluster’s.';
      const { rerender } = render(<MemorySettings />);
      await pick(user, 'alpha-old');

      state.clusters = state.clusters!.filter((c) => displayName(c) !== 'alpha-old');
      rerender(<MemorySettings />);
      expect(trigger()).toHaveTextContent('Unavailable cluster');
      expect(screen.getByText('This cluster is no longer available.')).toBeInTheDocument();
      expect(screen.queryByRole('textbox')).not.toBeInTheDocument();
      expect(screen.getByRole('button', { name: 'Clear memory' })).toBeDisabled();

      await pick(user, 'Every cluster');
      expect(screen.getByRole('textbox', { name: 'Custom instructions' })).toHaveValue('Every cluster’s.');
    });

    // Base UI resets a value its items lack to its first value, every cluster: a
    // replacement pick must land, by pointer and by typing on the closed trigger.
    it.each([
      ['a click', async (user: ReturnType<typeof userEvent.setup>) => pick(user, 'dev')],
      [
        'typing on the closed trigger',
        async (user: ReturnType<typeof userEvent.setup>) => {
          trigger().focus();
          await user.keyboard('d');
        },
      ],
    ])('moves from a gone cluster to another picked by %s', async (_, pickDev) => {
      const user = userEvent.setup();
      instructions['id-dev'] = 'Dev’s.';
      instructions[''] = 'Every cluster’s.';
      const { rerender } = render(<MemorySettings />);
      await pick(user, 'alpha-old');
      state.clusters = state.clusters!.filter((c) => displayName(c) !== 'alpha-old');
      rerender(<MemorySettings />);

      await pickDev(user);
      expect(trigger()).toHaveTextContent('dev');
      expect(trigger()).toHaveFocus();
      expect(screen.getByRole('textbox', { name: 'Custom instructions' })).toHaveValue('Dev’s.');
    });

    it('keeps focus where it was as the picked cluster goes', async () => {
      const user = userEvent.setup();
      const { rerender } = render(<MemorySettings />);
      await pick(user, 'alpha-old');
      const gone = () => state.clusters!.filter((c) => displayName(c) !== 'alpha-old');

      expect(trigger()).toHaveFocus();
      state.clusters = gone();
      rerender(<MemorySettings />);
      expect(trigger()).toHaveTextContent('Unavailable cluster');
      expect(trigger()).toHaveFocus();
    });

    it('returns focus to the trigger when the picked cluster goes while its popup is open', async () => {
      const user = userEvent.setup();
      const { rerender } = render(<MemorySettings />);
      await pick(user, 'alpha-old');
      await user.click(trigger());
      const option = await screen.findByRole('option', { name: /dev/ });
      option.focus();
      expect(option).toHaveFocus();

      state.clusters = state.clusters!.filter((c) => displayName(c) !== 'alpha-old');
      rerender(<MemorySettings />);
      expect(trigger()).toHaveTextContent('Unavailable cluster');
      expect(trigger()).toHaveFocus();
    });

    it('takes no focus to the picker when the picked cluster goes while focus is elsewhere', async () => {
      const user = userEvent.setup();
      const { rerender } = render(<MemorySettings />);
      await pick(user, 'alpha-old');
      await pick(user, 'zeta-old');
      screen.getByRole('textbox', { name: 'Custom instructions' }).focus();

      state.clusters = state.clusters!.filter((c) => displayName(c) !== 'zeta-old');
      rerender(<MemorySettings />);
      expect(trigger()).toHaveTextContent('Unavailable cluster');
      expect(trigger()).not.toHaveFocus();
    });

    // Disabled: still in the kubeconfig, so in neither of the scope's lists, but a record.
    it('stays on the cluster it was opened on once it is disabled', async () => {
      const user = userEvent.setup();
      host.settingsClusterId = 'id-prod';
      instructions['id-prod'] = 'Prod’s.';
      const { rerender } = render(<MemorySettings />);
      fireEvent.click(screen.getByRole('button', { name: 'Clear memory' }));
      state.contexts = ['dev'];
      rerender(<MemorySettings />);
      expect(screen.getByRole('dialog')).toHaveAccessibleName('Clear memory for prod?');
      await user.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Cancel' }));

      expect(trigger()).toHaveTextContent('prod');
      expect(screen.getByRole('textbox', { name: 'Custom instructions' })).toHaveValue('Prod’s.');

      // Base UI keeps the value only while an item holds it.
      await user.click(trigger());
      expect(await screen.findByRole('option', { name: 'prod' })).toBeInTheDocument();
    });

    it('opens on a disabled cluster, with its memories', () => {
      host.settingsClusterId = 'id-prod';
      state.contexts = ['dev'];
      watched.memories = [memory(), memory({ id: 'm2', clusterID: 'id-dev', body: 'Dev is shared.' })];
      render(<MemorySettings />);
      expect(trigger()).toHaveTextContent('prod');
      expect(watched.ids.at(-1)).toBe('id-prod');
      expect(screen.getByText('Treat its pods as prod.')).toBeInTheDocument();
      expect(screen.queryByText('Dev is shared.')).toBeNull();
    });

    it('subscribes no memory watch for a picked cluster before the clusters arrive', () => {
      state.clusters = null;
      host.settingsClusterId = 'id-prod';
      render(<MemorySettings />);
      expect(watched.ids.every((id) => id === undefined)).toBe(true);
    });

    // Cluster names are attacker-controlled: an escape must be spelled out.
    it('spells out invisible characters in cluster names', async () => {
      state.clusters = [cluster('prod', { name: 'prod\u202e' })];
      const user = userEvent.setup();
      render(<MemorySettings />);
      await user.click(trigger());

      const option = await screen.findByRole('option', { name: /prod/ });
      expect(within(option).getByTitle('An invisible character')).toBeInTheDocument();
      await user.click(option);
      expect(within(trigger()).getByTitle('An invisible character')).toBeInTheDocument();
      expect(trigger().textContent).not.toContain('\u202e');
    });
  });

  describe('memories', () => {
    const ALL = [
      memory(),
      memory({ id: 'm2', clusterID: null, name: 'prefs', body: 'Answer briefly.' }),
      memory({ id: 'm3', clusterID: 'id-dev', name: 'dev', body: 'Dev is shared.' }),
    ];

    it('heads the memories with what they are for', () => {
      render(<MemorySettings />);
      expect(screen.getByRole('heading', { name: 'Memories' })).toBeInTheDocument();
      expect(
        screen.getByText('Read at the start of each chat. You can edit or remove any memory.'),
      ).toBeInTheDocument();
    });

    it("shows every cluster's memories alone, off a watch that names no cluster", () => {
      watched.memories = ALL;
      render(<MemorySettings />);
      expect(watched.ids.at(-1)).toBeNull();
      expect(screen.getByText('Answer briefly.')).toBeInTheDocument();
      expect(screen.queryByText('Treat its pods as prod.')).toBeNull();
      expect(screen.queryByText('Dev is shared.')).toBeNull();
    });

    it("shows a cluster's own memories alone, off its own watch", async () => {
      watched.memories = ALL;
      const user = userEvent.setup();
      render(<MemorySettings />);
      await pick(user, 'prod');

      expect(watched.ids.at(-1)).toBe('id-prod');
      expect(screen.getByText('Treat its pods as prod.')).toBeInTheDocument();
      expect(screen.queryByText('Answer briefly.')).toBeNull();
      expect(screen.queryByText('Dev is shared.')).toBeNull();
    });

    it('waits for the snapshot, never drawing the empty state', () => {
      watched.phase = 'connecting';
      render(<MemorySettings />);
      expect(screen.queryByText('No memories yet.')).toBeNull();
      expect(screen.getByText('Loading...')).toBeInTheDocument();
    });

    it('says so when the memories are refused before any arrive, holding Clear and Add', () => {
      watched.phase = 'failed';
      render(<MemorySettings />);
      expect(screen.getByText('The memories could not be loaded.')).toBeInTheDocument();
      expect(screen.queryByText('Loading...')).toBeNull();
      expect(screen.getByRole('button', { name: 'Clear memory' })).toBeDisabled();
      expect(screen.getByRole('button', { name: 'Add memory' })).toBeDisabled();
    });

    it('waits for the clusters while a cluster is picked', () => {
      state.clusters = null;
      host.settingsClusterId = 'id-prod';
      render(<MemorySettings />);
      expect(screen.queryByText('This cluster is no longer available.')).toBeNull();
      expect(screen.getByText('Loading...')).toBeInTheDocument();
    });

    it('says the clusters could not be loaded when they are refused before a picked one arrives', () => {
      state.clusters = null;
      state.clustersFailed = true;
      host.settingsClusterId = 'id-prod';
      render(<MemorySettings />);
      expect(screen.getByText('The clusters could not be loaded.')).toBeInTheDocument();
      expect(screen.queryByText('Loading...')).toBeNull();
    });

    // Every cluster's memories outlast the last cluster record, and depend on none.
    it.each([
      ['there is no cluster record', { clusters: [] }],
      ['the clusters are loading', { clusters: null }],
      ['the clusters could not be loaded', { clustersFailed: true }],
    ])("lists every cluster's memories while %s", (_, clusters) => {
      Object.assign(state, clusters);
      watched.memories = [ALL[1]];
      render(<MemorySettings />);
      expect(watched.ids.at(-1)).toBeNull();
      expect(screen.getByText('Answer briefly.')).toBeInTheDocument();
      expect(screen.getByRole('button', { name: 'Add memory' })).toBeEnabled();
      expect(screen.getByRole('button', { name: 'Clear memory' })).toBeEnabled();
    });
  });

  describe('instructions', () => {
    const box = () => screen.getByRole('textbox', { name: 'Custom instructions' });

    it('draws the instructions, given to every chat, over the memories', () => {
      render(<MemorySettings />);
      expect(screen.getByText('Given to every chat.')).toBeInTheDocument();
      expect(box().compareDocumentPosition(screen.getByRole('heading', { name: 'Memories' }))).toBe(
        Node.DOCUMENT_POSITION_FOLLOWING,
      );
    });

    it("reads each scope's own stored instructions", async () => {
      const user = userEvent.setup();
      instructions[''] = 'Keep answers brief.';
      instructions['id-prod'] = 'This is production.';
      render(<MemorySettings />);
      expect(box()).toHaveValue('Keep answers brief.');
      await pick(user, 'prod');
      expect(box()).toHaveValue('This is production.');
    });

    it('drops their text on a scope switch', async () => {
      const user = userEvent.setup();
      render(<MemorySettings />);
      fireEvent.change(box(), { target: { value: 'Answer briefly.' } });
      await pick(user, 'prod');
      expect(box()).toHaveValue('');
    });
  });

  describe('Add memory', () => {
    const add = () => screen.getByRole('button', { name: 'Add memory' });
    const newMemory = () => screen.queryByRole('textbox', { name: 'New memory' });

    it.each([
      ['every cluster', undefined, null],
      ['a cluster', 'prod', 'id-prod'],
    ])("saves a new memory for %s with the scope's cluster", async (_, scope, clusterID) => {
      const user = userEvent.setup();
      render(<MemorySettings />);
      if (scope) await pick(user, scope);

      await user.click(add());
      expect(add()).toBeDisabled();
      await user.type(newMemory()!, 'Use traefik.');
      await user.keyboard('{Meta>}{Enter}{/Meta}');

      expect(saveMock).toHaveBeenCalledWith(
        { input: { id: null, clusterID, name: 'use-traefik', body: 'Use traefik.' } },
        SHOWS_OWN_ERROR,
      );
      expect(newMemory()).toBeNull();
      expect(add()).toBeEnabled();
    });

    it('saves a memory for every cluster with no cluster record', async () => {
      state.clusters = [];
      const user = userEvent.setup();
      render(<MemorySettings />);
      await user.click(add());
      await user.type(newMemory()!, 'Use traefik.');
      await user.keyboard('{Meta>}{Enter}{/Meta}');

      expect(saveMock).toHaveBeenCalledWith(
        { input: { id: null, clusterID: null, name: 'use-traefik', body: 'Use traefik.' } },
        SHOWS_OWN_ERROR,
      );
    });

    it('closes an open editor on a scope switch', async () => {
      const user = userEvent.setup();
      render(<MemorySettings />);
      await user.click(add());
      expect(newMemory()).toBeInTheDocument();

      await pick(user, 'prod');
      expect(newMemory()).toBeNull();
      expect(add()).toBeEnabled();
    });
  });

  describe('Clear memory', () => {
    const MEMORIES = [
      memory(),
      memory({ id: 'm2', clusterID: 'id-prod', name: 'more', body: 'Pages go to ops.' }),
      memory({ id: 'm3', clusterID: null, name: 'prefs', body: 'Answer briefly.' }),
    ];

    async function openConfirm(user: ReturnType<typeof userEvent.setup>) {
      await user.click(screen.getByRole('button', { name: 'Clear memory' }));
      return screen.findByRole('dialog');
    }

    it("asks before clearing every cluster's memory, counting its memories alone", async () => {
      watched.memories = MEMORIES;
      const user = userEvent.setup();
      render(<MemorySettings />);

      const confirm = await openConfirm(user);
      expect(confirm).toHaveAccessibleName('Clear memory for every cluster?');
      expect(confirm).toHaveAccessibleDescription(
        "This deletes the custom instructions and 1 memory for every cluster. Each cluster's own are kept.",
      );
    });

    it("asks before clearing a cluster's memory, naming it and counting its memories", async () => {
      watched.memories = MEMORIES;
      const user = userEvent.setup();
      render(<MemorySettings />);
      await pick(user, 'prod');

      const confirm = await openConfirm(user);
      expect(confirm).toHaveAccessibleName('Clear memory for prod?');
      expect(confirm).toHaveAccessibleDescription(
        "This deletes its custom instructions and 2 memories. Other clusters aren't affected.",
      );
    });

    it('spells out invisible characters in the name', async () => {
      state.clusters = [cluster('prod', { name: 'prod\u202e' })];
      const user = userEvent.setup();
      render(<MemorySettings />);
      await pick(user, /prod/);

      const confirm = await openConfirm(user);
      expect(within(confirm).getByTitle('An invisible character')).toBeInTheDocument();
      expect(confirm.textContent).not.toContain('\u202e');
    });

    // The count would be wrong, and the clear would take rows the user was never told of.
    it.each([
      [
        'the memories are loading',
        () => {
          watched.phase = 'connecting';
        },
      ],
      [
        'the memories are reconnecting',
        () => {
          watched.phase = 'reconnecting';
        },
      ],
    ])('holds Clear memory while %s', (_, arrange) => {
      arrange();
      render(<MemorySettings />);
      expect(screen.getByRole('button', { name: 'Clear memory' })).toBeDisabled();
    });

    it.each(['reconnecting', 'failed'])(
      'gives no count once the memories are %s under an open confirm',
      async (phase) => {
        watched.memories = MEMORIES;
        const user = userEvent.setup();
        const { rerender } = render(<MemorySettings />);
        const confirm = await openConfirm(user);

        watched.memories = [];
        watched.phase = phase;
        rerender(<MemorySettings />);
        expect(confirm).toHaveAccessibleDescription(
          "This deletes the custom instructions and the memories for every cluster. Each cluster's own are kept.",
        );
      },
    );

    it('holds Clear while the memories reconnect under an open confirm', async () => {
      const user = userEvent.setup();
      const { rerender } = render(<MemorySettings />);
      const confirm = await openConfirm(user);

      watched.phase = 'reconnecting';
      rerender(<MemorySettings />);
      expect(within(confirm).getByRole('button', { name: 'Clear' })).toBeDisabled();
    });

    it("gives no count of a cluster's memories, and holds Clear, once they reconnect under an open confirm", async () => {
      watched.memories = MEMORIES;
      const user = userEvent.setup();
      const { rerender } = render(<MemorySettings />);
      await pick(user, 'prod');
      const confirm = await openConfirm(user);

      watched.phase = 'reconnecting';
      rerender(<MemorySettings />);
      expect(confirm).toHaveAccessibleDescription(
        "This deletes its custom instructions and its memories. Other clusters aren't affected.",
      );
      expect(within(confirm).getByRole('button', { name: 'Clear' })).toBeDisabled();
    });

    // Its scope would fall back to every cluster, and the clear with it.
    it("closes the confirm once its cluster's record is gone", async () => {
      const user = userEvent.setup();
      const { rerender } = render(<MemorySettings />);
      await pick(user, 'prod');
      await openConfirm(user);

      state.clusters = state.clusters!.filter((c) => displayName(c) !== 'prod');
      rerender(<MemorySettings />);
      expect(screen.queryByRole('dialog')).toBeNull();
      expect(clearMock).not.toHaveBeenCalled();
    });

    it("clears every cluster's memory with no cluster record", async () => {
      state.clusters = [];
      watched.memories = [MEMORIES[2]];
      const user = userEvent.setup();
      render(<MemorySettings />);

      const confirm = await openConfirm(user);
      expect(confirm).toHaveAccessibleDescription(/1 memory for every cluster/);
      await user.click(within(confirm).getByRole('button', { name: 'Clear' }));
      expect(clearMock).toHaveBeenCalledWith(null);
    });

    it('Cancel closes, clearing nothing', async () => {
      const user = userEvent.setup();
      render(<MemorySettings />);

      const confirm = await openConfirm(user);
      await user.click(within(confirm).getByRole('button', { name: 'Cancel' }));
      expect(screen.queryByRole('dialog')).toBeNull();
      expect(clearMock).not.toHaveBeenCalled();
    });

    // Local-Server's answer: the watch drops each cleared memory and the
    // instructions' query answers empty.
    it.each([
      ['every cluster', undefined, null, 'Answer briefly.'],
      ['a cluster', 'prod', 'id-prod', 'Treat its pods as prod.'],
    ])('clears %s, closing once it lands and dropping what it cleared', async (_, scope, clusterID, body) => {
      watched.memories = MEMORIES;
      instructions[clusterID ?? ''] = 'Keep answers brief.';
      clearMock.mockImplementation(async () => {
        watched.memories = MEMORIES.filter((m) => m.clusterID !== clusterID);
        storeInstructions(clusterID, '');
        return null;
      });
      const user = userEvent.setup();
      render(<MemorySettings />);
      if (scope) await pick(user, scope);
      expect(screen.getByText(body)).toBeInTheDocument();
      expect(screen.getByRole('textbox', { name: 'Custom instructions' })).toHaveValue('Keep answers brief.');

      const confirm = await openConfirm(user);
      await user.click(within(confirm).getByRole('button', { name: 'Clear' }));

      expect(clearMock).toHaveBeenCalledWith(clusterID);
      await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
      expect(screen.queryByText(body)).toBeNull();
      expect(screen.getByRole('textbox', { name: 'Custom instructions' })).toHaveValue('');
    });

    it('holds Clear while the clear is in flight', async () => {
      let land!: (refusal: string | null) => void;
      clearMock.mockImplementation(
        () =>
          new Promise((resolve) => {
            land = resolve;
          }),
      );
      const user = userEvent.setup();
      render(<MemorySettings />);

      const confirm = await openConfirm(user);
      const clear = within(confirm).getByRole('button', { name: 'Clear' });
      await user.click(clear);
      expect(clear).toBeDisabled();
      expect(within(confirm).getByRole('button', { name: 'Cancel' })).toBeDisabled();
      await user.keyboard('{Escape}');
      expect(screen.getByRole('dialog')).toBeInTheDocument();

      await act(async () => land(null));
      expect(screen.queryByRole('dialog')).toBeNull();
    });

    it('keeps the confirm open and says why when the clear is refused', async () => {
      clearMock.mockResolvedValue('This cluster is gone.');
      const user = userEvent.setup();
      render(<MemorySettings />);

      const confirm = await openConfirm(user);
      await user.click(within(confirm).getByRole('button', { name: 'Clear' }));

      expect(await within(confirm).findByRole('alert')).toHaveTextContent('This cluster is gone.');
      expect(within(confirm).getByRole('button', { name: 'Clear' })).toBeEnabled();

      await user.click(within(confirm).getByRole('button', { name: 'Cancel' }));
      await openConfirm(user);
      expect(screen.queryByRole('alert')).toBeNull();
    });
  });
});
