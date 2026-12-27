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

import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import type { Exclusion } from '@/lib/log-viewer';

import { ExcludedWarning } from './excluded-warning';

const exclusion = (container: string, over: Partial<Exclusion> = {}): Exclusion => ({
  stream: {
    namespace: 'prod',
    podName: 'web-1',
    containerName: container,
    previous: false,
    instance: `i-${container}`,
  },
  reason: 'read-failed',
  message: 'the node answered 503',
  token: `x-${container}`,
  ...over,
});

describe('ExcludedWarning', () => {
  it('names one container, why, and the server’s words', () => {
    render(<ExcludedWarning excluded={[exclusion('app')]} onReload={() => {}} />);
    const warning = screen.getByTestId('log-excluded');
    expect(warning).toHaveTextContent(
      'One container instance is left out of this view. Its lines won’t show until you reload, but a container that restarts shows again.',
    );
    expect(warning).toHaveTextContent('prod/web-1/app: could not be read (the node answered 503)');
  });

  it('names each of several, a denied one and a previous instance as such, and a reason it does not know as it came', () => {
    const excluded = [
      exclusion('app', { reason: 'denied', message: '' }),
      exclusion('sidecar', { stream: { ...exclusion('sidecar').stream, previous: true } }),
      exclusion('init', { reason: 'constructor', message: 'why' }),
    ];
    render(<ExcludedWarning excluded={excluded} onReload={() => {}} />);
    expect(screen.getByText(/3 container instances are left out/)).toBeInTheDocument();
    expect(screen.getAllByRole('listitem').map((item) => item.textContent)).toEqual([
      'prod/web-1/app: not allowed to read its log',
      'prod/web-1/sidecar (previous): could not be read (the node answered 503)',
      'prod/web-1/init: constructor (why)',
    ]);
  });

  it('counts a container’s previous and current instances apart', () => {
    const previous = { ...exclusion('app').stream, previous: true, instance: 'i-app-0' };
    render(
      <ExcludedWarning
        excluded={[exclusion('app'), exclusion('app', { stream: previous, token: 'x-app-0' })]}
        onReload={() => {}}
      />,
    );
    expect(screen.getByText(/2 container instances are left out/)).toBeInTheDocument();
    expect(screen.getAllByRole('listitem')).toHaveLength(2);
  });

  it('draws cluster text as text, spelling out what would hide', () => {
    render(<ExcludedWarning excluded={[exclusion('app', { message: '<b>x</b>\u202e' })]} onReload={() => {}} />);
    expect(screen.getByRole('listitem').querySelector('b')).toBeNull();
    expect(screen.getByRole('listitem')).toHaveTextContent('<b>x</b>');
  });

  it('reloads on Reload', () => {
    const onReload = vi.fn();
    render(<ExcludedWarning excluded={[exclusion('app')]} onReload={onReload} />);
    fireEvent.click(screen.getByRole('button', { name: 'Reload' }));
    expect(onReload).toHaveBeenCalledTimes(1);
  });
});
