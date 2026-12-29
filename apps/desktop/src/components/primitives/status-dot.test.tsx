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

import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import type { Tone } from '@/lib/tone';

import { StatusDot } from './status-dot';

describe('StatusDot', () => {
  it.each<[Tone, string]>([
    ['error', 'bg-destructive'],
    ['attention', 'bg-warning'],
    ['ok', 'bg-success'],
    ['muted', 'bg-muted-foreground/50'],
  ])('draws the %s tone as a circle filled %s', (tone, fill) => {
    render(<StatusDot tone={tone} />);
    const dot = screen.getByTestId('status-dot');
    expect(dot).toHaveAttribute('data-tone', tone);
    expect(dot).toHaveClass('rounded-full', fill);
    expect(dot).not.toHaveAttribute('data-syncing');
    expect(screen.queryByTestId('syncing-icon')).not.toBeInTheDocument();
  });

  it('draws the turning arrow in the tone’s colour while syncing', () => {
    render(<StatusDot tone="attention" syncing />);
    const dot = screen.getByTestId('status-dot');
    expect(dot).toHaveAttribute('data-syncing');
    expect(dot).toHaveClass('text-warning');
    expect(dot).toContainElement(screen.getByTestId('syncing-icon'));
  });

  // Green says caught up.
  it('draws an ok arrow neutral, and keeps its tone', () => {
    render(<StatusDot tone="ok" syncing />);
    const dot = screen.getByTestId('status-dot');
    expect(dot).toHaveAttribute('data-tone', 'ok');
    expect(dot).toHaveClass('text-muted-foreground');
    expect(dot).not.toHaveClass('text-success');
  });

  it.each([false, true])('is an image named by its label, syncing %s', (syncing) => {
    render(<StatusDot tone="error" syncing={syncing} label="Disconnected" title="Can’t reach the server" />);
    const dot = screen.getByRole('img', { name: 'Disconnected' });
    expect(dot).toHaveAttribute('title', 'Can’t reach the server');
  });

  it('is no image without a label', () => {
    render(<StatusDot tone="ok" />);
    expect(screen.queryByRole('img')).not.toBeInTheDocument();
  });

  it.each([false, true])('takes the caller’s classes, syncing %s', (syncing) => {
    render(<StatusDot tone="ok" syncing={syncing} className="mt-1" />);
    expect(screen.getByTestId('status-dot')).toHaveClass('mt-1');
  });
});
