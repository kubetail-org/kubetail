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

import { StatusPill, TonePill } from './status-pill';

const ZWSP = '\u200b';

describe('StatusPill', () => {
  it('draws its label through VisibleText, marked with its verdict', () => {
    const { container } = render(<StatusPill label={`Run${ZWSP}ning`} verdict="ok" />);
    expect(container.firstChild).toHaveAttribute('data-tone', 'ok');
    expect(screen.getByText(/^Run/)).toHaveTextContent('Run\\u{200B}ning');
  });

  // The pill cuts a long reason to its column.
  it('gives the whole label on hover', () => {
    const { container } = render(<StatusPill label="CreateContainerConfigError" verdict="failing" />);
    expect(container.firstChild).toHaveAttribute('title', 'CreateContainerConfigError');
  });

  // A tooltip cannot mark a spelled character, so it spells the label as text.
  it('spells invisible characters in the label on hover', () => {
    const { container } = render(<StatusPill label={`Run${ZWSP}ning`} verdict="ok" />);
    expect(container.firstChild).toHaveAttribute('title', 'Run\\u{200B}ning');
  });

  it('draws a failing label as a destructive badge with a red dot', () => {
    const { container } = render(<StatusPill label="CrashLoopBackOff" verdict="failing" />);
    expect(container.firstChild).toHaveAttribute('data-slot', 'badge');
    expect(container.firstChild).toHaveAttribute('data-variant', 'destructive');
    expect(container.firstChild).toHaveAttribute('data-tone', 'failing');
    expect(container.querySelector('[aria-hidden]')).toHaveClass('bg-destructive');
  });

  it('draws a pending label as a warning badge with an amber dot', () => {
    const { container } = render(<StatusPill label="ContainerCreating" verdict="pending" />);
    expect(container.firstChild).toHaveAttribute('data-slot', 'badge');
    expect(container.firstChild).toHaveAttribute('data-variant', 'warning');
    expect(container.firstChild).toHaveAttribute('data-tone', 'pending');
    expect(container.querySelector('[aria-hidden]')).toHaveClass('bg-warning');
  });

  it('draws any other verdict as a muted badge with its dot green or grey', () => {
    const { container } = render(<StatusPill label="Running" verdict="ok" />);
    expect(container.firstChild).toHaveAttribute('data-slot', 'badge');
    expect(container.firstChild).toHaveClass('bg-secondary', 'text-foreground');

    const dot = (verdict: 'ok' | 'paused') =>
      render(<StatusPill label="x" verdict={verdict} />).container.querySelector('[aria-hidden]');
    expect(dot('ok')).toHaveClass('bg-success');
    expect(dot('paused')).toHaveClass('bg-muted-foreground/50');
  });
});

describe('TonePill', () => {
  it('draws its label in its tone’s badge, marked with its tone', () => {
    const { container } = render(<TonePill label="Warning" tone="attention" />);
    expect(container.firstChild).toHaveAttribute('data-tone', 'attention');
    expect(container.firstChild).toHaveAttribute('data-variant', 'warning');
    expect(screen.getByText('Warning').closest('.text-destructive')).toBeNull();
  });

  it('draws a muted tone with its dot', () => {
    const { container } = render(<TonePill label="Normal" tone="muted" />);
    expect(container.querySelector('[aria-hidden]')).toHaveClass('bg-muted-foreground/50');
  });
});
