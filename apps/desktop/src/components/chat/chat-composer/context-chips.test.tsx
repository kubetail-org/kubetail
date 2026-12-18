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
import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';

import { DashboardViewProvider, NONE_REMOVED, useDashboardContext, useShowDashboardPage } from '@/lib/dashboard-view';
import type { ShownPage } from '@/lib/dashboard-view';

import { ContextChips } from './context-chips';

const noop = () => {};

const VIEW = { label: 'Pods · All namespaces' };
const POD = { kind: 'Pod', name: 'worker-6b7c9d8f5-r7tnv' };

const chips = () => screen.getAllByRole('listitem');

describe('ContextChips', () => {
  it('labels the view and the open object', () => {
    render(<ContextChips view={VIEW} object={POD} onRemoveView={noop} onRemoveObject={noop} />);
    expect(chips().map((c) => c.textContent)).toEqual(['Pods · All namespaces', 'Pod · worker-6b7c9d8f5-r7tnv']);
  });

  // In the design's 335px the two chips do not fit one line, so the object's wraps under the view's.
  it('wraps the chips onto further lines rather than clip them', () => {
    render(<ContextChips view={VIEW} object={POD} onRemoveView={noop} onRemoveObject={noop} />);
    expect(screen.getByRole('list')).toHaveClass('flex-wrap');
    for (const chip of chips()) expect(chip).toHaveClass('max-w-full');
  });

  it('draws no row with no chip', () => {
    const { container } = render(<ContextChips view={null} object={null} onRemoveView={noop} onRemoveObject={noop} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("names what each × leaves out, and calls its chip's removal", () => {
    const onRemoveView = vi.fn();
    const onRemoveObject = vi.fn();
    render(<ContextChips view={VIEW} object={POD} onRemoveView={onRemoveView} onRemoveObject={onRemoveObject} />);

    fireEvent.click(screen.getByRole('button', { name: "Don't send the view" }));
    expect(onRemoveView).toHaveBeenCalledOnce();
    expect(onRemoveObject).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: "Don't send Pod worker-6b7c9d8f5-r7tnv" }));
    expect(onRemoveObject).toHaveBeenCalledOnce();
  });

  // An object's name is cluster text: a reordering character in it is spelled, never obeyed.
  it("spells a reordering character in an object's name, with no title", () => {
    const { container } = render(
      <ContextChips view={null} object={{ kind: 'Pod', name: 'web‮1-dab' }} onRemoveView={noop} onRemoveObject={noop} />,
    );
    expect(container.querySelectorAll('mark')).toHaveLength(1);
    expect(chips()[0].textContent).toContain('\\u{202E}');
    expect(chips()[0].textContent).not.toContain('‮');
    expect(container.querySelector('li [title]:not(mark)')).toBeNull();
  });

  // A label is an attribute, which cannot mark a character: it is spelled there too.
  it("spells a reordering character in the ×'s label", () => {
    render(<ContextChips view={null} object={{ kind: 'Pod', name: 'web\u202e1-dab' }} onRemoveObject={noop} />);
    expect(screen.getByRole('button', { name: "Don't send Pod web\\u{202E}1-dab" })).toBeInTheDocument();
  });

  it('draws no × where nothing can be removed, as on a held send', () => {
    render(<ContextChips view={VIEW} object={POD} />);
    expect(chips()).toHaveLength(2);
    expect(screen.queryByRole('button')).toBeNull();
  });
});

// The chips over the dashboard's view, as the composer draws them.
function Chips({ page }: { page: ShownPage }) {
  useShowDashboardPage(page, undefined);
  const [removed, setRemoved] = useState(NONE_REMOVED);
  const { view, object, removeView, removeObject } = useDashboardContext(removed, setRemoved);
  return <ContextChips view={view} object={object} onRemoveView={removeView} onRemoveObject={removeObject} />;
}

describe('a removed chip', () => {
  it('comes back when the view changes', () => {
    const pods: ShownPage = { page: 'KIND', label: 'Pods', apiVersion: 'v1', resource: 'pods', served: true };
    const { rerender } = render(
      <DashboardViewProvider>
        <Chips page={pods} />
      </DashboardViewProvider>,
    );
    fireEvent.click(screen.getByRole('button', { name: "Don't send the view" }));
    expect(screen.queryByRole('list')).toBeNull();

    rerender(
      <DashboardViewProvider>
        <Chips page={{ page: 'EVENTS', label: 'Events' }} />
      </DashboardViewProvider>,
    );
    expect(chips().map((c) => c.textContent)).toEqual(['Events · All namespaces']);
  });
});
