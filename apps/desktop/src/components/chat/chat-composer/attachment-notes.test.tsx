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

import { AttachmentNotes } from './attachment-notes';

const file = (path: string) => ({ kind: 'File' as const, path });

const folder = { kind: 'Folder' as const, path: '/code' };
const NO_ACCESS = 'An attached folder is sent as its path alone, and gives this chat no access to it.';

describe('AttachmentNotes', () => {
  it('draws nothing for files within the limit', () => {
    const { container } = render(<AttachmentNotes attachments={[file('/a')]} dropped={0} grantable />);
    expect(container).toBeEmptyDOMElement();
  });

  it('says one picked item was not attached', () => {
    render(<AttachmentNotes attachments={[]} dropped={1} grantable />);
    expect(screen.getByText("1 picked item wasn't attached: Kubetail couldn't read it.")).toBeInTheDocument();
  });

  it('says an attached folder gives the chat no access, and where to grant it in the sandbox', () => {
    const { rerender } = render(<AttachmentNotes attachments={[folder]} dropped={0} grantable={false} />);
    expect(screen.getByText(NO_ACCESS)).toBeInTheDocument();

    rerender(<AttachmentNotes attachments={[folder]} dropped={0} grantable />);
    expect(
      screen.getByText(`${NO_ACCESS} To let its commands read the folder, grant it in Settings.`),
    ).toBeInTheDocument();
  });

  it('says how many to remove past the limit', () => {
    const many = Array.from({ length: 11 }, (_, i) => file(`/f${i}`));
    render(<AttachmentNotes attachments={many} dropped={2} grantable />);
    expect(screen.getByText('A message carries at most 10 attachments. Remove 1 to send it.')).toBeInTheDocument();
    expect(screen.getByText("2 picked items weren't attached: Kubetail couldn't read them.")).toBeInTheDocument();
  });
});
