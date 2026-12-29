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

import { StatusPill } from './status-pill';

const ZWSP = '\u200b';

describe('StatusPill', () => {
  it('is a badge marked with its tone', () => {
    const { container } = render(<StatusPill label="Running" tone="ok" />);
    expect(container.firstChild).toHaveAttribute('data-slot', 'badge');
    expect(container.firstChild).toHaveAttribute('data-tone', 'ok');
  });

  it.each<[Tone, string, string]>([
    ['error', 'destructive', 'bg-destructive'],
    ['attention', 'warning', 'bg-warning'],
    ['ok', 'secondary', 'bg-success'],
    ['muted', 'secondary', 'bg-muted-foreground/50'],
  ])('draws the %s tone on a %s badge, with its dot', (tone, variant, dot) => {
    const { container } = render(<StatusPill label="Status" tone={tone} />);
    expect(container.firstChild).toHaveAttribute('data-variant', variant);
    expect(screen.getByTestId('status-dot')).toHaveClass(dot);
  });

  it('draws a secondary badge’s label in the foreground colour', () => {
    const { container, rerender } = render(<StatusPill label="Running" tone="ok" />);
    expect(container.firstChild).toHaveClass('text-foreground');

    rerender(<StatusPill label="CrashLoopBackOff" tone="error" />);
    expect(container.firstChild).not.toHaveClass('text-foreground');
  });

  it('draws ok on a success badge when tinted', () => {
    const { container } = render(<StatusPill label="Healthy" tone="ok" tinted />);
    expect(container.firstChild).toHaveAttribute('data-variant', 'success');
    expect(container.firstChild).not.toHaveClass('text-foreground');
  });

  it('keeps a muted pill muted when tinted', () => {
    const { container } = render(<StatusPill label="Inactive" tone="muted" tinted />);
    expect(container.firstChild).toHaveAttribute('data-variant', 'secondary');
  });

  // Green says caught up, so a syncing ok pill is drawn muted, but keeps its tone.
  it('draws the syncing arrow, and an ok pill muted, while syncing', () => {
    const { container } = render(<StatusPill label="Syncing" tone="ok" syncing tinted />);
    expect(container.firstChild).toHaveAttribute('data-tone', 'ok');
    expect(container.firstChild).toHaveAttribute('data-variant', 'secondary');
    expect(screen.getByTestId('status-dot')).toHaveAttribute('data-syncing');
  });

  it('keeps a worse tone’s badge while syncing', () => {
    const { container } = render(<StatusPill label="Syncing" tone="attention" syncing />);
    expect(container.firstChild).toHaveAttribute('data-variant', 'warning');
  });

  it('draws its label through VisibleText', () => {
    render(<StatusPill label={`Run${ZWSP}ning`} tone="ok" />);
    expect(screen.getByText(/^Run/)).toHaveTextContent('Run\\u{200B}ning');
  });

  // The pill cuts a long label to its column. A tooltip cannot mark a spelled character, so it
  // spells the label as text.
  it('gives the whole label on hover, its invisible characters spelled', () => {
    const { container, rerender } = render(<StatusPill label="CreateContainerConfigError" tone="error" />);
    expect(container.firstChild).toHaveAttribute('title', 'CreateContainerConfigError');

    rerender(<StatusPill label={`Run${ZWSP}ning`} tone="ok" />);
    expect(container.firstChild).toHaveAttribute('title', 'Run\\u{200B}ning');
  });
});
