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

import { fireEvent, render, renderHook, screen } from '@testing-library/react';
import { type ReactNode, useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { Model } from './models';

// The watch's seam: the frames it has delivered, folded by the provider's own
// reducer, and how many times a component ran it.
const { watch } = vi.hoisted(() => ({
  watch: {} as { frames?: unknown[]; phase?: string; options?: unknown; opened: number },
}));
vi.mock('@/lib/graphql/use-folded-subscription', () => ({
  perFrame:
    <D, R>(step: (prev: R | undefined, frame: D) => R) =>
    (prev: R | undefined, frames: D[]) =>
      frames.reduce<R | undefined>(step, prev),
  useFoldedSubscription: (_args: unknown, reduce: (prev: unknown, frames: unknown[]) => unknown, options: unknown) => {
    watch.options = options;
    watch.opened += 1;
    const data = watch.frames ? reduce(undefined, watch.frames) : undefined;
    return { data, connected: true, phase: watch.phase ?? (data === undefined ? 'connecting' : 'live') };
  },
}));
vi.mock('@/gql', () => ({ graphql: () => ({}) }));

const { ModelsProvider, catalogRuns, modelOf, providersOf, seedPick, shortLabel, useModels } = await import('./models');

const wrapper = ({ children }: { children: ReactNode }) => <ModelsProvider>{children}</ModelsProvider>;

const opus: Model = {
  provider: { id: 'anthropic', label: 'Anthropic' },
  id: 'claude-opus-5',
  label: 'Opus 5',
  efforts: ['low', 'high'],
  defaultEffort: 'high',
};
const fake: Model = {
  provider: { id: 'fake', label: 'Fake' },
  id: 'fake',
  label: 'Fake model',
  efforts: [],
  defaultEffort: '',
};

beforeEach(() => {
  watch.frames = undefined;
  watch.phase = undefined;
  watch.options = undefined;
  watch.opened = 0;
});

describe('useModels', () => {
  it('has answered nothing before the first frame', () => {
    const { result } = renderHook(() => useModels(), { wrapper });
    expect(result.current).toEqual({ models: [], snapshotComplete: false, live: false, failed: false });
  });

  it('serves the catalog in the order the server sent it', () => {
    watch.frames = [{ modelsStateWatch: [opus, fake] }];
    const { result } = renderHook(() => useModels(), { wrapper });
    expect(result.current.snapshotComplete).toBe(true);
    expect(result.current.models.map((m) => m.id)).toEqual(['claude-opus-5', 'fake']);
  });

  // A Local-Server with no provider answers with nothing, which is a different thing
  // from not having answered: one disables Send with a placeholder, the other waits.
  it('has answered an empty catalog', () => {
    watch.frames = [{ modelsStateWatch: [] }];
    const { result } = renderHook(() => useModels(), { wrapper });
    expect(result.current).toEqual({ models: [], snapshotComplete: true, live: true, failed: false });
  });

  // A catalog held through a reconnect still names its models, but may list one that left
  // meanwhile.
  it('serves a held catalog as not live', () => {
    watch.frames = [{ modelsStateWatch: [opus] }];
    watch.phase = 'reconnecting';
    const { result } = renderHook(() => useModels(), { wrapper });
    expect(result.current).toEqual({ models: [opus], snapshotComplete: true, live: false, failed: false });
  });

  // A connection that comes or goes changes the list: the latest frame is the
  // catalog.
  it('says a watch failed before its first frame', () => {
    watch.phase = 'failed';
    const { result } = renderHook(() => useModels(), { wrapper });
    expect(result.current).toEqual({ models: [], snapshotComplete: false, live: false, failed: true });
  });

  it('follows the latest frame', () => {
    watch.frames = [{ modelsStateWatch: [opus] }, { modelsStateWatch: [opus, fake] }];
    const { result } = renderHook(() => useModels(), { wrapper });
    expect(result.current.models).toEqual([opus, fake]);
  });

  // The provider holds the window's one stream, shared by every reader.
  it('opens one shared stream however many read it', () => {
    renderHook(() => [useModels(), useModels(), useModels()], { wrapper });
    expect(watch.opened).toBe(1);
    expect(watch.options).toBeUndefined();
  });

  // A state watch's first frame is its snapshot: a reader mounting after it reads the
  // provider's catalog rather than waiting on a frame that never comes again.
  it('serves the catalog to a reader that mounts after the first frame', async () => {
    watch.frames = [{ modelsStateWatch: [opus] }];
    function Reader() {
      return <p>{useModels().models.map((m) => m.label)}</p>;
    }
    function Pane() {
      const [open, setOpen] = useState(false);
      return open ? (
        <Reader />
      ) : (
        <button type="button" onClick={() => setOpen(true)}>
          Open
        </button>
      );
    }
    render(<Pane />, { wrapper });
    fireEvent.click(screen.getByRole('button', { name: 'Open' }));
    expect(await screen.findByText('Opus 5')).toBeInTheDocument();
    expect(watch.opened).toBe(1);
  });

  it('refuses a reader outside the provider', () => {
    const spy = vi.spyOn(console, 'error').mockImplementation(() => {});
    expect(() => renderHook(() => useModels())).toThrow('useModels must be used inside <ModelsProvider>');
    spy.mockRestore();
  });
});

describe('seedPick', () => {
  it("starts on the chat's last answer, at the effort it ran", () => {
    expect(seedPick([opus, fake], { providerID: 'anthropic', id: 'claude-opus-5', effort: 'low' })).toEqual({
      model: { providerID: 'anthropic', id: 'claude-opus-5' },
      effort: 'low',
    });
  });

  it("starts on the catalog's first model when there is no answer to follow", () => {
    expect(seedPick([opus, fake], null)).toEqual({
      model: { providerID: 'anthropic', id: 'claude-opus-5' },
      effort: 'high',
    });
  });

  // A pick moves only by the user's hand: a chat whose last answer's model, provider
  // or effort the catalog dropped stays on it, and its composer holds Send.
  it.each([
    { what: 'a model the catalog dropped', answer: { providerID: 'anthropic', id: 'claude-sonnet-5', effort: 'low' } },
    { what: 'a provider that lists nothing', answer: { providerID: 'chatgpt', id: 'gpt-6.1-sol', effort: 'medium' } },
    { what: 'an effort the model dropped', answer: { providerID: 'anthropic', id: 'claude-opus-5', effort: 'xhigh' } },
  ])('keeps the last answer on $what', ({ answer }) => {
    expect(seedPick([opus, fake], answer)).toEqual({
      model: { providerID: answer.providerID, id: answer.id },
      effort: answer.effort,
    });
  });

  it('has nothing to pick from in an empty catalog but the last answer', () => {
    expect(seedPick([], null)).toBeUndefined();
    expect(seedPick([], { providerID: 'fake', id: 'fake', effort: 'low' })).toEqual({
      model: { providerID: 'fake', id: 'fake' },
      effort: 'low',
    });
  });
});

describe('modelOf', () => {
  it('finds a model by provider and id', () => {
    expect(modelOf([opus, fake], { providerID: 'fake', id: 'fake' })).toBe(fake);
  });

  it('is null for a model the catalog no longer offers', () => {
    expect(modelOf([opus], { providerID: 'fake', id: 'fake' })).toBeNull();
    expect(modelOf([opus], null)).toBeNull();
  });
});

// Local-Server refuses a send on a model it does not hold, or on an effort the
// model does not list; a model with no levels takes the empty effort alone.
describe('catalogRuns', () => {
  const ref = { providerID: 'anthropic', id: 'claude-opus-5' };

  it('runs a model the catalog offers, on an effort it lists', () => {
    expect(catalogRuns([opus], { model: ref, effort: 'low' })).toBe(true);
    expect(catalogRuns([opus], { model: ref, effort: 'max' })).toBe(false);
    expect(catalogRuns([fake], { model: ref, effort: 'low' })).toBe(false);
  });

  it('runs a model with no levels on the empty effort alone', () => {
    const plain = { providerID: 'fake', id: 'fake' };
    expect(catalogRuns([fake], { model: plain, effort: '' })).toBe(true);
    expect(catalogRuns([fake], { model: plain, effort: 'high' })).toBe(false);
  });
});

describe('providersOf', () => {
  it('lists each provider once, in the order its first model comes', () => {
    const haiku = { ...opus, id: 'claude-haiku-5' };
    expect(providersOf([opus, fake, haiku])).toEqual([opus.provider, fake.provider]);
    expect(providersOf([])).toEqual([]);
  });
});

describe('shortLabel', () => {
  it("drops the Claude prefix from Anthropic's models alone", () => {
    expect(shortLabel({ ...opus, label: 'Claude Opus 5.5' })).toBe('Opus 5.5');
    expect(shortLabel(opus)).toBe('Opus 5');
    expect(shortLabel({ ...fake, label: 'Claude Fake' })).toBe('Claude Fake');
  });
});
