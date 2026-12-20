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
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { AttachButton } from './attach-button';

const plus = () => screen.getByRole('button', { name: 'Attach files or folders' });

describe('AttachButton', () => {
  it('opens the one picker for files and folders straight away', async () => {
    const onPick = vi.fn();
    render(<AttachButton oneOSPicker onPick={onPick} disabled={false} />);
    await userEvent.click(plus());
    expect(onPick).toHaveBeenCalledExactlyOnceWith('filesAndFolders');
  });

  it('asks for files or a folder first where no picker takes both', async () => {
    const onPick = vi.fn();
    render(<AttachButton oneOSPicker={false} onPick={onPick} disabled={false} />);
    await userEvent.click(plus());
    await userEvent.click(await screen.findByRole('menuitem', { name: 'Files…' }));
    expect(onPick).toHaveBeenLastCalledWith('files');
    await userEvent.click(plus());
    await userEvent.click(await screen.findByRole('menuitem', { name: 'Folder…' }));
    expect(onPick).toHaveBeenLastCalledWith('folder');
  });

  it('opens nothing while disabled', () => {
    render(<AttachButton oneOSPicker onPick={vi.fn()} disabled />);
    expect(plus()).toBeDisabled();
  });

  it('opens why nothing can be attached, and no picker', async () => {
    const onPick = vi.fn();
    render(<AttachButton oneOSPicker onPick={onPick} disabled={false} unavailable="No sandbox here." />);
    await userEvent.click(plus());
    expect(await screen.findByText('No sandbox here.')).toBeInTheDocument();
    expect(onPick).not.toHaveBeenCalled();
  });
});
