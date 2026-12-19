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

import { act, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useSyncExternalStore } from 'react';
import { describe, expect, it, vi } from 'vitest';

// The dialog's watch, which re-renders its reader, as the real watch does.
const { useObjectMock, store } = vi.hoisted(() => ({
  useObjectMock: vi.fn(),
  store: { watched: {}, listeners: new Set<() => void>() },
}));
const subscribe = (listener: () => void) => {
  store.listeners.add(listener);
  return () => store.listeners.delete(listener);
};
useObjectMock.mockImplementation(() => useSyncExternalStore(subscribe, () => store.watched));
vi.mock('@/lib/cluster-cached-data-object', () => ({ useClusterCachedDataObjectStateWatch: useObjectMock }));

const { ObjectYamlDialog } = await import('./object-yaml-dialog');

const POD = { apiVersion: 'v1', resource: 'pods', kind: 'Pod', uid: 'u1', namespace: 'default', name: 'web-1' };
const NODE = { apiVersion: 'v1', resource: 'nodes', kind: 'Node', uid: 'n1', namespace: '', name: 'node-a' };

const row = (phase: string, uid = 'u1') => ({
  uid,
  name: 'web-1',
  rawJSON: { apiVersion: 'v1', kind: 'Pod', status: { phase } },
});

type Row = { uid: string; name: string; rawJSON: unknown };

// `object` undefined is a watch with no value yet, null one whose cache lacks the object.
// `last` is the last object the watch was sent.
const watch = (object: Row | null | undefined, last: Row | undefined, phase = 'live', active = true) =>
  act(() => {
    store.watched = { object, last, active, phase };
    store.listeners.forEach((listener) => listener());
  });

const dialog = () => screen.getByRole('dialog');
const code = () => dialog().querySelector('pre:not([aria-hidden])')!;
const gutter = () => code().previousElementSibling!;

describe('ObjectYamlDialog', () => {
  it('stays closed without an object', () => {
    watch(null, undefined);
    render(<ObjectYamlDialog object={undefined} onClose={vi.fn()} />);
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('heads the object with its name, and its kind and namespace, live', async () => {
    watch(row('Running'), row('Running'));
    render(<ObjectYamlDialog object={POD} onClose={vi.fn()} />);
    expect(await screen.findByRole('dialog', { name: 'web-1' })).toHaveClass('h-165', 'w-220');
    expect(dialog()).toHaveAccessibleDescription('Pod · default · YAML · live');
    // Copy has no fill in either theme; Close is 32px beside it.
    expect(within(dialog()).getByRole('button', { name: 'Copy' })).toHaveClass('bg-transparent', 'dark:bg-transparent');
    expect(within(dialog()).getByRole('button', { name: 'Close' })).toHaveClass('size-8');
  });

  it('leaves a cluster-scoped object’s namespace out', async () => {
    const node = { ...row('Ready', 'n1'), name: 'node-a' };
    watch(node, node);
    render(<ObjectYamlDialog object={NODE} onClose={vi.fn()} />);
    expect(await screen.findByRole('dialog')).toHaveAccessibleDescription('Node · YAML · live');
    expect(within(dialog()).getByText(/updates as the/)).toHaveTextContent('Live · updates as the node changes');
  });

  it('numbers each line of the body, and colours it once the grammar arrives', async () => {
    watch(row('Running'), row('Running'));
    render(<ObjectYamlDialog object={POD} onClose={vi.fn()} />);
    await screen.findByRole('dialog');
    expect(code()).toHaveTextContent('phase: Running');
    expect(gutter().textContent).toBe('1\n2\n3\n4');
    expect(gutter()).toHaveAttribute('aria-hidden', 'true');
    expect(code()).toHaveClass('[&_.hljs-attr]:text-foreground', '[&_.hljs-string]:text-primary');
    await waitFor(() => expect(code().querySelector('.hljs-attr')).toHaveTextContent('apiVersion'));
  });

  it('spells an invisible character in the body and the name', async () => {
    const named = { ...row('Running'), rawJSON: { metadata: { name: 'a​b' } } };
    watch(named, named);
    render(<ObjectYamlDialog object={{ ...POD, name: 'a​b' }} onClose={vi.fn()} />);
    await screen.findByRole('dialog');
    expect(code().querySelector('mark')).toHaveAttribute('title', 'An invisible character');
    expect(within(dialog()).getByRole('heading')).toHaveAttribute('title', 'a\\u{200B}b');
  });

  it('follows the object as it changes', async () => {
    watch(row('Pending'), row('Pending'));
    render(<ObjectYamlDialog object={POD} onClose={vi.fn()} />);
    await screen.findByRole('dialog');
    watch(row('Running'), row('Running'));
    expect(code()).toHaveTextContent('phase: Running');
    expect(within(dialog()).getByText(/updates as the/)).toHaveTextContent('Live · updates as the pod changes');
  });

  it('keeps the last version through a reconnect, and marks it once the object is gone', async () => {
    watch(row('Running'), row('Running'));
    render(<ObjectYamlDialog object={POD} onClose={vi.fn()} />);
    await screen.findByRole('dialog');
    watch(row('Running'), row('Running'), 'reconnecting');
    expect(code()).toHaveTextContent('phase: Running');
    expect(within(dialog()).getByText('Reconnecting · showing the last version')).toBeInTheDocument();
    expect(dialog()).toHaveAccessibleDescription('Pod · default · YAML');

    watch(null, row('Running'));
    expect(code()).toHaveTextContent('phase: Running');
    expect(within(dialog()).getByText('Deleted · its last version').parentElement).toHaveClass('text-destructive');
    expect(dialog()).toHaveAccessibleDescription('Pod · default · YAML · deleted');
  });

  it('drops the last version and disables Copy when the watch is refused', async () => {
    watch(row('Running'), row('Running'));
    render(<ObjectYamlDialog object={POD} onClose={vi.fn()} />);
    await screen.findByRole('dialog');
    watch(undefined, undefined, 'failed');
    expect(code()).toBeNull();
    expect(within(dialog()).getByText('Couldn’t read this object from the cache.')).toBeInTheDocument();
    expect(within(dialog()).getByRole('button', { name: 'Copy' })).toBeDisabled();
    expect(dialog()).toHaveAccessibleDescription('Pod · default · YAML · unavailable');
  });

  it('drops the last version while another cache of the cluster loads, and never calls it deleted', async () => {
    watch(row('Running'), row('Running'));
    render(<ObjectYamlDialog object={POD} onClose={vi.fn()} />);
    await screen.findByRole('dialog');
    watch(undefined, undefined, 'connecting');
    expect(code()).toBeNull();
    expect(within(dialog()).getByText('Loading…')).toBeInTheDocument();
    expect(within(dialog()).getByRole('button', { name: 'Copy' })).toBeDisabled();
    watch(null, undefined);
    expect(within(dialog()).getByText('This object is no longer in the cluster.')).toBeInTheDocument();
    expect(within(dialog()).queryByText('Deleted · its last version')).not.toBeInTheDocument();
  });

  it('waits for the snapshot, then says so when the object is not in it', async () => {
    watch(undefined, undefined, 'connecting');
    render(<ObjectYamlDialog object={POD} onClose={vi.fn()} />);
    await screen.findByRole('dialog');
    expect(within(dialog()).getByText('Loading…')).toBeInTheDocument();
    expect(within(dialog()).getByRole('button', { name: 'Copy' })).toBeDisabled();
    watch(null, undefined);
    expect(within(dialog()).getByText('This object is no longer in the cluster.')).toBeInTheDocument();
    expect(dialog()).toHaveAccessibleDescription('Pod · default · YAML');
  });

  it('watches nothing until it opens, then the object', async () => {
    useObjectMock.mockClear();
    watch(row('Running'), row('Running'));
    const { rerender } = render(<ObjectYamlDialog object={undefined} onClose={vi.fn()} />);
    expect(useObjectMock).not.toHaveBeenCalled();
    rerender(<ObjectYamlDialog object={POD} onClose={vi.fn()} />);
    await screen.findByRole('dialog');
    expect(useObjectMock).toHaveBeenCalledWith(POD);
  });

  it('lets the keyboard reach and scroll the YAML', async () => {
    const user = userEvent.setup();
    watch(row('Running'), row('Running'));
    render(<ObjectYamlDialog object={POD} onClose={vi.fn()} />);
    await screen.findByRole('dialog');
    const pane = within(dialog()).getByRole('region', { name: 'YAML' });
    expect(pane).toHaveClass('focus-visible:ring-2');
    // The dialog moves focus in on open; the walk starts from Close once it has.
    await waitFor(() => expect(dialog()).toContainElement(document.activeElement as HTMLElement));
    within(dialog()).getByRole('button', { name: 'Close' }).focus();
    await user.tab();
    expect(pane).toHaveFocus();
  });

  it('says so without an active cache', async () => {
    watch(undefined, undefined, 'connecting', false);
    render(<ObjectYamlDialog object={POD} onClose={vi.fn()} />);
    await screen.findByRole('dialog');
    expect(within(dialog()).getByText('No synced cache for this cluster.')).toBeInTheDocument();
  });

  it('copies the whole YAML', async () => {
    const user = userEvent.setup();
    watch(row('Running'), row('Running'));
    render(<ObjectYamlDialog object={POD} onClose={vi.fn()} />);
    await user.click(await screen.findByRole('button', { name: 'Copy' }));
    expect(await navigator.clipboard.readText()).toBe('apiVersion: v1\nkind: Pod\nstatus:\n  phase: Running\n');
  });

  it('says why a Secret’s data is missing', async () => {
    watch(row('Running'), row('Running'));
    render(<ObjectYamlDialog object={POD} onClose={vi.fn()} />);
    await screen.findByRole('dialog');
    expect(
      within(dialog()).getByText('As cached: managed fields left out, Secret values redacted'),
    ).toBeInTheDocument();
  });

  it('closes on its X and on Escape', async () => {
    const user = userEvent.setup();
    const onClose = vi.fn();
    watch(row('Running'), row('Running'));
    render(<ObjectYamlDialog object={POD} onClose={onClose} />);
    await user.click(await screen.findByRole('button', { name: 'Close' }));
    expect(onClose).toHaveBeenCalledTimes(1);
    await user.keyboard('{Escape}');
    expect(onClose).toHaveBeenCalledTimes(2);
  });

  it('shows another object handed to it while open, never under the last one’s body', async () => {
    watch(row('Running'), row('Running'));
    const { rerender } = render(<ObjectYamlDialog object={POD} onClose={vi.fn()} />);
    expect(await screen.findByRole('dialog', { name: 'web-1' })).toBeInTheDocument();
    expect(code()).toHaveTextContent('phase: Running');
    watch(undefined, undefined, 'connecting');
    rerender(<ObjectYamlDialog object={NODE} onClose={vi.fn()} />);
    expect(await screen.findByRole('dialog', { name: 'node-a' })).toHaveAccessibleDescription('Node · YAML');
    expect(within(dialog()).getByText('Loading…')).toBeInTheDocument();
    expect(within(dialog()).getByRole('button', { name: 'Copy' })).toBeDisabled();
  });

  it('closes when its object is taken away, and drops its watch', async () => {
    watch(row('Running'), row('Running'));
    const { rerender } = render(<ObjectYamlDialog object={POD} onClose={vi.fn()} />);
    await screen.findByRole('dialog');
    rerender(<ObjectYamlDialog object={undefined} onClose={vi.fn()} />);
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    // The watch goes with the dialog.
    expect(store.listeners.size).toBe(0);
  });
});
