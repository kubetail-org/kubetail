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

import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import type { Cluster } from '@/lib/clusters';
import type { Catalog, Model } from '@/lib/models';
import { MAC_USER_AGENT, NON_MAC_USER_AGENT, mockTauriWindow, restoreUserAgent, setUserAgent } from '@/test-utils';

const { catalog, clusters, useAppShortcuts, cardProps } = vi.hoisted(() => ({
  catalog: { current: undefined as unknown as Catalog },
  clusters: {
    current: undefined as unknown as { clusters: Cluster[] | null; phase: string; defaultClusterID?: string },
  },
  useAppShortcuts: vi.fn(),
  cardProps: { current: null as { clusters: Cluster[] | null } | null },
}));
vi.mock('@/lib/app-shortcuts', () => ({ useAppShortcuts }));
vi.mock('@/lib/models', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/models')>()),
  useModels: () => catalog.current,
}));
vi.mock('@/lib/clusters', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/clusters')>()),
  useClusters: () => clusters.current,
}));
// The tiles read the credentials; their own suite covers them.
vi.mock('./provider-tiles', () => ({ ProviderTiles: () => <div data-testid="provider-tiles" /> }));
// The menu reads the theme; its own suite covers it.
vi.mock('./color-scheme-menu', () => ({ ColorSchemeMenu: () => <div data-testid="color-scheme-menu" /> }));
// The cards write through a mutation; their own suite covers them.
vi.mock('./cluster-cards', () => ({
  ClusterCards: (props: { clusters: Cluster[] | null }) => {
    cardProps.current = props;
    return <div data-testid="cluster-cards" />;
  },
}));
// `WindowControls` (drawn off macOS) drives the native window.
const { factory } = mockTauriWindow();
vi.mock('@tauri-apps/api/window', () => factory());

const { OnboardingScreen } = await import('./screen');

const CHATGPT: Model = {
  provider: { id: 'chatgpt', label: 'ChatGPT' },
  id: 'gpt-5.5',
  label: 'GPT-5.5',
  efforts: ['medium'],
  defaultEffort: 'medium',
  isDefault: true,
};

function cluster(id: string, context: string, { enabled = true, present = true } = {}): Cluster {
  return {
    id,
    spec: { name: '', enabled, isDefault: false, source: { kubeconfig: { context } } },
    status: { source: { kubeconfig: { isPresent: present, isDefault: false, cluster: { name: context } } } },
  } as unknown as Cluster;
}

const button = (name: string) => screen.getByRole('button', { name });
const scene = () => screen.getByTestId('sample-window').getAttribute('data-scene');

// Renders the screen past its splash and clicks through `path`.
function renderAt(path: string[], onFinish = vi.fn(), props: { expandMs?: number } = {}) {
  const view = render(<OnboardingScreen onFinish={onFinish} splashMs={10} {...props} />);
  act(() => {
    vi.advanceTimersByTime(10);
  });
  for (const name of path) fireEvent.click(button(name));
  return { ...view, onFinish };
}

const TO_MODEL = ['Get started', 'Let’s go'];
const TO_QUESTION = [...TO_MODEL, 'Continue', 'Continue'];

beforeEach(() => {
  vi.useFakeTimers();
  catalog.current = { models: [], snapshotComplete: true, live: true, phase: 'live' };
  clusters.current = {
    clusters: [cluster('a', 'minikube'), cluster('b', 'prod-eu-west-1'), cluster('c', 'staging', { enabled: false })],
    phase: 'live',
    defaultClusterID: 'a',
  };
  setUserAgent(MAC_USER_AGENT);
});

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  restoreUserAgent();
});

describe('OnboardingScreen', () => {
  it('shows the splash, then the welcome', () => {
    render(<OnboardingScreen onFinish={vi.fn()} splashMs={10} />);
    const splash = screen.getByTestId('onboarding-splash');
    expect(within(splash).getByRole('progressbar', { name: 'Starting' })).toBeInTheDocument();
    expect(within(splash).getByTestId('app-mark')).toHaveClass('size-24');
    expect(within(splash).getByTestId('onboarding-band')).toBeInTheDocument();
    act(() => {
      vi.advanceTimersByTime(10);
    });
    expect(screen.queryByTestId('onboarding-splash')).not.toBeInTheDocument();
    expect(screen.getByRole('heading', { level: 1, name: 'Welcome to Kubetail' })).toBeInTheDocument();
  });

  it('welcomes with three highlights over the sample window', () => {
    renderAt([]);
    expect(screen.getAllByRole('listitem').map((li) => li.textContent)).toEqual([
      'Ask in plain wordsYour model reads logs and cluster state for you.',
      'Every cluster, liveLogs and events from every kube context.',
      'You approve every changeKeys stay in your keychain. Reads run freely; changes ask first.',
    ]);
    expect(scene()).toBe('welcome');
    expect(screen.getByTestId('sample-window')).toHaveAttribute('aria-hidden', 'true');
  });

  it('previews the three steps from Get started, and goes back to the welcome', () => {
    renderAt(['Get started']);
    expect(screen.getByRole('heading', { level: 1, name: 'Set up in three quick steps' })).toBeInTheDocument();
    expect(scene()).toBe('steps');
    expect(screen.getAllByRole('listitem').map((li) => li.textContent)).toEqual([
      '1Connect a model',
      '2Choose clusters',
      '3Ask a question',
    ]);
    fireEvent.click(button('Back'));
    expect(screen.getByRole('heading', { level: 1, name: 'Welcome to Kubetail' })).toBeInTheDocument();
  });

  it('skips the intro straight to the first step', () => {
    renderAt(['Skip intro']);
    expect(screen.getByRole('heading', { level: 1, name: 'Connect a model' })).toBeInTheDocument();
  });

  it('fills the window', () => {
    const { container } = renderAt([]);
    expect(container.firstElementChild).toHaveClass('h-(--app-min-h)');
  });

  it('drags the window by its top band, with the color scheme inside it', () => {
    renderAt([]);
    const band = screen.getByTestId('onboarding-band');
    expect(band).toHaveAttribute('data-tauri-drag-region', 'deep');
    expect(band).toHaveClass('h-14');
    // A drag from the band closes an open list: the press is clicked through.
    const pressed = vi.fn();
    band.addEventListener('click', pressed);
    fireEvent.pointerDown(band, { button: 0 });
    expect(pressed).toHaveBeenCalledOnce();
    expect(band).toContainElement(screen.getByTestId('color-scheme-menu'));
    expect(band).not.toContainElement(button('Get started'));
  });

  it('reserves the traffic lights on macOS and draws no caption buttons', () => {
    renderAt([]);
    expect(screen.getByTestId('traffic-light-gutter')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Close' })).not.toBeInTheDocument();
  });

  it('draws the caption buttons off macOS, after the color scheme', () => {
    setUserAgent(NON_MAC_USER_AGENT);
    renderAt([]);
    expect(screen.queryByTestId('traffic-light-gutter')).not.toBeInTheDocument();
    const band = screen.getByTestId('onboarding-band');
    for (const name of ['Minimize', 'Maximize', 'Close']) {
      const caption = within(band).getByRole('button', { name });
      expect(
        screen.getByTestId('color-scheme-menu').compareDocumentPosition(caption) & Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    }
  });

  it('registers the app shortcuts off macOS alone, where no native menu does', () => {
    const { unmount } = renderAt([]);
    expect(useAppShortcuts).toHaveBeenLastCalledWith(false);
    unmount();
    setUserAgent(NON_MAC_USER_AGENT);
    renderAt([]);
    expect(useAppShortcuts).toHaveBeenLastCalledWith(true);
  });

  it('holds Continue on the first step until the catalog serves a provider', () => {
    const { rerender, onFinish } = renderAt(TO_MODEL);
    expect(screen.getByRole('img', { name: 'Step 1 of 3' })).toBeInTheDocument();
    expect(screen.getByTestId('provider-tiles')).toBeInTheDocument();
    expect(button('Continue')).toBeDisabled();

    catalog.current = { models: [CHATGPT], snapshotComplete: true, live: false, phase: 'reconnecting' };
    rerender(<OnboardingScreen onFinish={onFinish} splashMs={10} />);
    expect(button('Continue')).toBeDisabled();

    catalog.current = { models: [CHATGPT], snapshotComplete: true, live: true, phase: 'live' };
    rerender(<OnboardingScreen onFinish={onFinish} splashMs={10} />);
    expect(button('Continue')).toBeEnabled();
    expect(screen.getByRole('heading', { level: 1, name: 'ChatGPT is connected' })).toBeInTheDocument();
  });

  it('names the connected model in the sample window', () => {
    catalog.current = { models: [CHATGPT], snapshotComplete: true, live: true, phase: 'live' };
    renderAt(TO_MODEL);
    const sample = screen.getByTestId('sample-window');
    expect(within(sample).getByText('GPT-5.5 via ChatGPT')).toBeInTheDocument();
    expect(within(sample).getByText(/Medium/)).toBeInTheDocument();
  });

  it('skips setup from any step, finishing with no question', () => {
    const { onFinish } = renderAt(TO_MODEL);
    fireEvent.click(button('Skip setup'));
    expect(onFinish).toHaveBeenCalledExactlyOnceWith(null);
  });

  it('lists the clusters the kubeconfig holds, and goes back to the models', () => {
    catalog.current = { models: [CHATGPT], snapshotComplete: true, live: true, phase: 'live' };
    clusters.current.clusters!.push(cluster('d', 'gone', { present: false }));
    renderAt([...TO_MODEL, 'Continue']);
    expect(screen.getByRole('img', { name: 'Step 2 of 3' })).toBeInTheDocument();
    expect(cardProps.current?.clusters?.map((c) => c.id)).toEqual(['a', 'b', 'c']);
    const sample = screen.getByTestId('sample-window');
    expect(within(sample).getByText('Your clusters live in the omnibox')).toBeInTheDocument();
    fireEvent.click(button('Back'));
    expect(screen.getByRole('heading', { level: 1, name: 'ChatGPT is connected' })).toBeInTheDocument();
  });

  it('passes no cluster list while the watch has none', () => {
    catalog.current = { models: [CHATGPT], snapshotComplete: true, live: true, phase: 'live' };
    clusters.current = { clusters: null, phase: 'connecting' };
    renderAt([...TO_MODEL, 'Continue']);
    expect(cardProps.current?.clusters).toBeNull();
  });

  describe('the first question', () => {
    beforeEach(() => {
      catalog.current = { models: [CHATGPT], snapshotComplete: true, live: true, phase: 'live' };
    });

    const field = () => screen.getByRole('textbox', { name: 'Your first question' });
    const footerAsk = () => button('Ask');

    it('holds Ask until there is a question, which a suggestion fills', () => {
      renderAt(TO_QUESTION);
      expect(screen.getByRole('img', { name: 'Step 3 of 3' })).toBeInTheDocument();
      expect(footerAsk()).toBeDisabled();
      fireEvent.click(button('What changed on minikube today?'));
      expect(field()).toHaveValue('What changed on minikube today?');
      expect(footerAsk()).toBeEnabled();
    });

    it('stretches into the app, then finishes on the default cluster', () => {
      const { onFinish } = renderAt(TO_QUESTION, vi.fn(), { expandMs: 100 });
      fireEvent.change(field(), { target: { value: '  Which pods restarted?  ' } });
      fireEvent.click(footerAsk());
      expect(onFinish).not.toHaveBeenCalled();
      act(() => {
        vi.advanceTimersByTime(100);
      });
      expect(onFinish).toHaveBeenCalledExactlyOnceWith({ question: 'Which pods restarted?', clusterID: 'a' });
    });

    it('asks a cluster the question names, switching the omnibox to it', () => {
      const { onFinish } = renderAt(TO_QUESTION, vi.fn(), { expandMs: 100 });
      fireEvent.change(field(), { target: { value: 'Why is prod-eu-west-1 slow?' } });
      const sample = screen.getByTestId('sample-window');
      expect(within(sample).getByText('Switched to prod-eu-west-1')).toBeInTheDocument();
      fireEvent.submit(field().closest('form')!);
      act(() => {
        vi.advanceTimersByTime(100);
      });
      expect(onFinish).toHaveBeenCalledExactlyOnceWith({ question: 'Why is prod-eu-west-1 slow?', clusterID: 'b' });
    });

    it('does not match a cluster name inside a longer word, nor one turned off', () => {
      renderAt(TO_QUESTION);
      fireEvent.change(field(), { target: { value: 'Is minikube-dev or staging up?' } });
      expect(screen.queryByText(/Switched to/)).not.toBeInTheDocument();
    });

    it('finishes at once under reduced motion', () => {
      vi.stubGlobal('matchMedia', (query: string) => ({ matches: query.includes('reduce') }));
      const { onFinish } = renderAt(TO_QUESTION);
      fireEvent.change(field(), { target: { value: 'Hello' } });
      fireEvent.click(footerAsk());
      expect(onFinish).toHaveBeenCalledExactlyOnceWith({ question: 'Hello', clusterID: 'a' });
    });

    it('opens the app without a question when no cluster is on', () => {
      clusters.current = { clusters: [cluster('a', 'minikube', { enabled: false })], phase: 'live' };
      const { onFinish } = renderAt(TO_QUESTION);
      expect(
        screen.getByText('No cluster is on. Go back to turn one on, or open the app without a question.'),
      ).toBeInTheDocument();
      expect(field()).toBeDisabled();
      expect(screen.queryByRole('button', { name: 'Ask' })).not.toBeInTheDocument();
      fireEvent.click(button('Open the app'));
      expect(onFinish).toHaveBeenCalledExactlyOnceWith(null);
    });

    it('falls back to the first cluster turned on when none is the default', () => {
      clusters.current.defaultClusterID = undefined;
      clusters.current.clusters = [cluster('c', 'staging', { enabled: false }), cluster('b', 'prod')];
      const { onFinish } = renderAt(TO_QUESTION, vi.fn(), { expandMs: 1 });
      fireEvent.change(field(), { target: { value: 'Hello' } });
      fireEvent.click(footerAsk());
      act(() => {
        vi.advanceTimersByTime(1);
      });
      expect(onFinish).toHaveBeenCalledExactlyOnceWith({ question: 'Hello', clusterID: 'b' });
    });
  });
});
