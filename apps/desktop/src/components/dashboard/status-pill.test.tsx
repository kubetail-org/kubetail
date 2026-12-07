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

  it('draws a failing label in the destructive colour', () => {
    render(<StatusPill label="CrashLoopBackOff" verdict="failing" />);
    expect(screen.getByText('CrashLoopBackOff').closest('.text-destructive')).not.toBeNull();
  });

  it('draws its dot green, amber, red or grey', () => {
    const dot = (verdict: 'ok' | 'pending' | 'failing' | 'paused') =>
      render(<StatusPill label="x" verdict={verdict} />).container.querySelector('[aria-hidden]');
    expect(dot('ok')).toHaveClass('bg-emerald-500');
    expect(dot('pending')).toHaveClass('bg-amber-500');
    expect(dot('failing')).toHaveClass('bg-red-500');
    expect(dot('paused')).toHaveClass('bg-muted-foreground/50');
  });
});

describe('TonePill', () => {
  it('draws its label with its tone’s dot, marked with its tone', () => {
    const { container } = render(<TonePill label="Warning" tone="attention" />);
    expect(container.firstChild).toHaveAttribute('data-tone', 'attention');
    expect(container.querySelector('[aria-hidden]')).toHaveClass('bg-amber-500');
    expect(screen.getByText('Warning').closest('.text-destructive')).toBeNull();
  });

  it('draws an error label in the destructive colour', () => {
    render(<TonePill label="Failed" tone="error" />);
    expect(screen.getByText('Failed').closest('.text-destructive')).not.toBeNull();
  });
});
