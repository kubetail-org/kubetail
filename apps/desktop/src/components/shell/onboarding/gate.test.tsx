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
import { beforeEach, describe, expect, it, type Mock, vi } from 'vitest';

import type { DesktopSettings } from '@/lib/desktop-settings';

type Settings = {
  injected: DesktopSettings;
  update: Mock<(patch: DesktopSettings) => Promise<boolean>>;
  unsubscribe: Mock<() => void>;
  onUpdate?: (file: DesktopSettings) => void;
};

const settings = vi.hoisted((): Settings => ({ injected: {}, update: vi.fn(), unsubscribe: vi.fn() }));
vi.mock('@/lib/desktop-settings', () => ({
  readInjectedDesktopSettings: () => settings.injected,
  updateDesktopSettings: settings.update,
  subscribeDesktopSettings: (onUpdate: (file: DesktopSettings) => void) => {
    settings.onUpdate = onUpdate;
    return settings.unsubscribe;
  },
}));
// The screen reads the catalog and the credentials; its own suite covers it.
vi.mock('./screen', () => ({
  OnboardingScreen: ({ onFinish }: { onFinish: (finish: unknown) => void }) => (
    <>
      <button type="button" onClick={() => onFinish(null)}>
        finish
      </button>
      <button type="button" onClick={() => onFinish({ question: 'Why?', clusterID: 'a' })}>
        ask
      </button>
    </>
  ),
}));
// What the gate hands the app, as the app's layout would read it.
const firstQuestion = vi.hoisted(() => ({ current: null as { pending: unknown; taken: () => void } | null }));
vi.mock('@/lib/first-question', () => ({
  FirstQuestionProvider: ({
    value,
    children,
  }: {
    value: { pending: unknown; taken: () => void };
    children: unknown;
  }) => {
    firstQuestion.current = value;
    return children;
  },
}));

const { OnboardingGate } = await import('./gate');

function renderGate() {
  return render(
    <OnboardingGate>
      <p>the app</p>
    </OnboardingGate>,
  );
}

beforeEach(() => {
  settings.injected = { schemaVersion: 1 };
  settings.update.mockReset();
  settings.update.mockResolvedValue(true);
  settings.unsubscribe.mockReset();
  settings.onUpdate = undefined;
});

describe('OnboardingGate', () => {
  it('shows onboarding, not the app, until the flag is set', () => {
    renderGate();
    expect(screen.getByRole('button', { name: 'finish' })).toBeInTheDocument();
    expect(screen.queryByText('the app')).not.toBeInTheDocument();
  });

  it('goes straight to the app once onboarding is done', () => {
    settings.injected = { schemaVersion: 1, onboardingCompleted: true };
    renderGate();
    expect(screen.getByText('the app')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'finish' })).not.toBeInTheDocument();
    expect(settings.onUpdate).toBeUndefined();
  });

  it('shows onboarding for a flag that is not true', () => {
    settings.injected = { onboardingCompleted: 'yes' as unknown as boolean };
    renderGate();
    expect(screen.queryByText('the app')).not.toBeInTheDocument();
  });

  it('writes the flag and reveals the app when finished, listening until the write lands', async () => {
    renderGate();
    fireEvent.click(screen.getByRole('button', { name: 'finish' }));
    expect(settings.update).toHaveBeenCalledExactlyOnceWith({ onboardingCompleted: true });
    expect(screen.getByText('the app')).toBeInTheDocument();
    expect(settings.unsubscribe).not.toHaveBeenCalled();
    await act(async () => {});
    expect(settings.unsubscribe).toHaveBeenCalledOnce();
  });

  it('drops the notice once another window saves the flag', async () => {
    settings.update.mockResolvedValueOnce(false);
    renderGate();
    fireEvent.click(screen.getByRole('button', { name: 'finish' }));
    expect(await screen.findByRole('alert')).toBeInTheDocument();
    act(() => settings.onUpdate!({ schemaVersion: 1, onboardingCompleted: true }));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(screen.getByText('the app')).toBeInTheDocument();
  });

  it('shows no notice for a failed retry that resolves after another window saved the flag', async () => {
    let resolveRetry!: (landed: boolean) => void;
    settings.update.mockResolvedValueOnce(false).mockReturnValueOnce(
      new Promise<boolean>((resolve) => {
        resolveRetry = resolve;
      }),
    );
    renderGate();
    fireEvent.click(screen.getByRole('button', { name: 'finish' }));
    fireEvent.click(within(await screen.findByRole('alert')).getByRole('button', { name: 'Retry' }));
    act(() => settings.onUpdate!({ schemaVersion: 1, onboardingCompleted: true }));
    await act(async () => resolveRetry(false));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('keeps the app shown when the write fails, with a notice to retry it', async () => {
    settings.update.mockResolvedValueOnce(false).mockResolvedValueOnce(false);
    renderGate();
    fireEvent.click(screen.getByRole('button', { name: 'finish' }));
    expect(screen.getByText('the app')).toBeInTheDocument();
    const notice = await screen.findByRole('alert');
    expect(notice).toHaveTextContent('Couldn’t save your setup');

    // A retry that fails again keeps the notice; one that lands clears it.
    fireEvent.click(within(notice).getByRole('button', { name: 'Retry' }));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(await screen.findByRole('alert')).toBeInTheDocument();
    fireEvent.click(within(screen.getByRole('alert')).getByRole('button', { name: 'Retry' }));
    await act(async () => {});
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(settings.update).toHaveBeenCalledTimes(3);
    expect(screen.getByText('the app')).toBeInTheDocument();
  });

  it('dismisses the notice', async () => {
    settings.update.mockResolvedValueOnce(false);
    renderGate();
    fireEvent.click(screen.getByRole('button', { name: 'finish' }));
    fireEvent.click(within(await screen.findByRole('alert')).getByRole('button', { name: 'Dismiss' }));
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
    expect(settings.update).toHaveBeenCalledOnce();
  });

  it('shows no notice once the write lands', async () => {
    renderGate();
    fireEvent.click(screen.getByRole('button', { name: 'finish' }));
    await act(async () => {});
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('reveals the app when another window finishes onboarding', () => {
    renderGate();
    act(() => settings.onUpdate!({ schemaVersion: 1, colorSchemePreference: 'dark' }));
    expect(screen.queryByText('the app')).not.toBeInTheDocument();

    act(() => settings.onUpdate!({ schemaVersion: 1, onboardingCompleted: true }));
    expect(screen.getByText('the app')).toBeInTheDocument();
    expect(settings.update).not.toHaveBeenCalled();
  });

  it('hands the app the question asked on the last step, until the app takes it', () => {
    renderGate();
    fireEvent.click(screen.getByRole('button', { name: 'ask' }));
    expect(screen.getByText('the app')).toBeInTheDocument();
    expect(firstQuestion.current?.pending).toEqual({ question: 'Why?', clusterID: 'a' });
    act(() => firstQuestion.current!.taken());
    expect(firstQuestion.current?.pending).toBeNull();
  });

  it('hands the app no question when onboarding ends without one', () => {
    renderGate();
    fireEvent.click(screen.getByRole('button', { name: 'finish' }));
    expect(firstQuestion.current?.pending).toBeNull();
  });

  it('stops listening when it unmounts', () => {
    const { unmount } = renderGate();
    unmount();
    expect(settings.unsubscribe).toHaveBeenCalledOnce();
  });
});
