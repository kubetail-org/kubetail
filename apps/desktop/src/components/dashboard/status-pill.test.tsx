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

import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it } from 'vitest';

import { StatusPill } from './status-pill';

const ZWSP = '\u200b';

describe('StatusPill', () => {
  it('draws its label through VisibleText, marked with its tone', () => {
    const { container } = render(<StatusPill label={`Run${ZWSP}ning`} tone="ok" />);
    expect(container.firstChild).toHaveAttribute('data-tone', 'ok');
    expect(screen.getByText(/^Run/)).toHaveTextContent('Run\\u{200B}ning');
  });

  // The pill cuts a long reason to its column.
  it('gives the whole label on hover', () => {
    const { container } = render(<StatusPill label="CreateContainerConfigError" tone="failing" />);
    expect(container.firstChild).toHaveAttribute('title', 'CreateContainerConfigError');
  });

  // A tooltip cannot mark a spelled character, so it spells the label as text.
  it('spells invisible characters in the label on hover', () => {
    const { container } = render(<StatusPill label={`Run${ZWSP}ning`} tone="ok" />);
    expect(container.firstChild).toHaveAttribute('title', 'Run\\u{200B}ning');
  });

  it('draws a failing label in the destructive colour', () => {
    render(<StatusPill label="CrashLoopBackOff" tone="failing" />);
    expect(screen.getByText('CrashLoopBackOff').closest('.text-destructive')).not.toBeNull();
  });

  it('draws its dot green, amber, red or grey', () => {
    const dot = (tone: 'ok' | 'pending' | 'failing' | 'paused') =>
      render(<StatusPill label="x" tone={tone} />).container.querySelector('[aria-hidden]');
    expect(dot('ok')).toHaveClass('bg-emerald-500');
    expect(dot('pending')).toHaveClass('bg-amber-500');
    expect(dot('failing')).toHaveClass('bg-red-500');
    expect(dot('paused')).toHaveClass('bg-muted-foreground/50');
  });

  // A recovering pod's label says what its retry is doing; the detail names the container. The
  // tooltip repeats the label, which the pill may cut.
  it.each([
    ['hover', (pill: HTMLElement) => userEvent.hover(pill)],
    ['keyboard focus', () => userEvent.tab()],
  ])('gives its detail on %s', async (_, reach) => {
    render(
      <StatusPill
        label="Recovering · Waiting"
        tone="pending"
        detail="api exited with code 1. Kubernetes will retry."
      />,
    );
    const pill = screen.getByText('Recovering · Waiting');
    await reach(pill);
    await waitFor(() =>
      expect(document.querySelector('[data-slot=tooltip-content]')).toHaveTextContent(
        'Recovering · Waitingapi exited with code 1. Kubernetes will retry.',
      ),
    );
  });

  it('is not a tab stop without a detail', async () => {
    render(<StatusPill label="Running" tone="ok" />);
    await userEvent.tab();
    expect(document.body).toHaveFocus();
  });
});
