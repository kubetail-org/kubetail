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

  // An attachment's path is the user's pick, but a file can be named anything:
  // spelled out in the chip and its ×'s label, never in a title.
  it('draws each attachment by its path, spelling a reordering character, with a × that detaches it', () => {
    const onDetach = vi.fn();
    const { container } = render(
      <ContextChips
        view={null}
        object={null}
        attachments={[
          { kind: 'File', path: '/home/me/notes\u202etxt.yaml' },
          { kind: 'Folder', path: '/home/me/code' },
        ]}
        onDetach={onDetach}
      />,
    );
    expect(chips().map((c) => c.textContent)).toEqual(['/home/me/notes\\u{202E}txt.yaml', '/home/me/code']);
    expect(container.querySelector('li [title]:not(mark)')).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: "Don't send /home/me/notes\\u{202E}txt.yaml" }));
    expect(onDetach).toHaveBeenLastCalledWith('/home/me/notes\u202etxt.yaml');
    fireEvent.click(screen.getByRole('button', { name: "Don't send /home/me/code" }));
    expect(onDetach).toHaveBeenLastCalledWith('/home/me/code');
  });

  // Two paths that differ only in their spaces must not look alike.
  it("keeps a path's spaces and spells its trailing ones, in the chip and the ×'s label", () => {
    render(
      <ContextChips
        view={null}
        object={null}
        attachments={[
          { kind: 'File', path: '/srv/a  b' },
          { kind: 'File', path: '/srv/a b ' },
          { kind: 'File', path: '/srv/a b' },
        ]}
        onDetach={vi.fn()}
      />,
    );
    const [doubled, trailing] = chips();
    expect(doubled.textContent).toBe('/srv/a  b');
    expect(doubled.querySelector('span')).toHaveClass('whitespace-pre-wrap');
    expect(trailing.textContent).toBe('/srv/a b\\u{20}');
    expect(trailing.querySelector('mark')?.textContent).toBe('\\u{20}');
    const [removeDoubled, removeTrailing, removeSingle] = screen.getAllByRole('button');
    expect(removeDoubled).toHaveAccessibleName("Don't send /srv/a \\u{20}b");
    expect(removeTrailing).toHaveAccessibleName("Don't send /srv/a b\\u{20}");
    expect(removeSingle).toHaveAccessibleName("Don't send /srv/a b");
  });

  // A name can end in a newline, which neither wrapped text nor an accessible name shows.
  it("spells a newline that ends a path, in the chip and the ×'s label", () => {
    render(
      <ContextChips
        view={null}
        object={null}
        attachments={[
          { kind: 'File', path: '/tmp/report' },
          { kind: 'File', path: '/tmp/report\n' },
          { kind: 'File', path: '/tmp/x\n \n' },
          { kind: 'File', path: '/tmp/x\n\n \n' },
          { kind: 'File', path: '/tmp/a\tb' },
        ]}
        onDetach={vi.fn()}
      />,
    );
    expect(chips()[1].textContent).toBe('/tmp/report\\u{A}');
    const [plain, ended, mixed, mixedMore, tabbed] = screen.getAllByRole('button');
    expect(mixed).toHaveAccessibleName("Don't send /tmp/x\\u{A} \\u{A}");
    expect(mixedMore).toHaveAccessibleName("Don't send /tmp/x\\u{A}\\u{A} \\u{A}");
    expect(tabbed).toHaveAccessibleName("Don't send /tmp/a\\u{9}b");
    expect(plain).toHaveAccessibleName("Don't send /tmp/report");
    expect(ended).toHaveAccessibleName("Don't send /tmp/report\\u{A}");
  });

  it('draws attachments with no × on a send that left with them', () => {
    render(<ContextChips view={null} object={null} attachments={[{ kind: 'Folder', path: '/home/me/code' }]} />);
    expect(chips().map((c) => c.textContent)).toEqual(['/home/me/code']);
    expect(screen.queryByRole('button')).not.toBeInTheDocument();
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
