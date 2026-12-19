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

import { CombinedError } from 'urql';
import { describe, expect, it } from 'vitest';

import { failedWriteOf, refusalOf, savedUnread } from './refusal';

describe('refusalOf', () => {
  it("reads the server's words, else the transport's, else nothing", () => {
    expect(refusalOf(undefined)).toBeNull();
    expect(refusalOf(new CombinedError({ graphQLErrors: [{ message: 'That executable is already listed.' }] }))).toBe(
      'That executable is already listed.',
    );
    expect(refusalOf(new CombinedError({ networkError: new Error('socket closed') }))).toBe('[Network] socket closed');
  });
});

describe('savedUnread', () => {
  it('is a write that took though its answer could not be read, and nothing else', () => {
    const saved = new CombinedError({
      graphQLErrors: [{ message: 'The change was saved, but…', extensions: { code: 'KUBETAIL_SAVED_UNREAD' } }],
    });
    expect(savedUnread(saved)).toBe(true);
    expect(savedUnread(undefined)).toBe(false);
    expect(
      savedUnread(
        new CombinedError({ graphQLErrors: [{ message: 'no', extensions: { code: 'KUBETAIL_VALIDATION_ERROR' } }] }),
      ),
    ).toBe(false);
  });
});

describe('failedWriteOf', () => {
  const refused = (message: string, code?: string) =>
    new CombinedError({ graphQLErrors: [{ message, extensions: code === undefined ? {} : { code } }] });
  const MADE_NOTHING = 'Kubetail could not make that change.';

  it('shows the words Local-Server fixed for a coded refusal', () => {
    expect(failedWriteOf(refused('Record not found', 'KUBETAIL_RECORD_NOT_FOUND'))).toBe('Record not found');
  });

  // A folder grant refused for a link names the path and where it leads.
  // `ErrCannotBeDefault`: a cluster disabled from another window before Set as default landed.
  it('shows the fixed words of a validation error naming no rule', () => {
    expect(failedWriteOf(refused('Validation error', 'KUBETAIL_VALIDATION_ERROR'))).toBe('Validation error');
  });

  it('shows no words of a validation error naming its rule, which a check wrote and which can name a path', () => {
    const link = new CombinedError({
      graphQLErrors: [
        {
          message: '/Users/ana/link is a link to /Volumes/secret; grant /Volumes/secret instead.',
          extensions: { code: 'KUBETAIL_VALIDATION_ERROR', rule: 'link', target: '/Volumes/secret' },
        },
      ],
    });
    expect(failedWriteOf(link)).toBe(MADE_NOTHING);
  });

  it('shows no uncoded or internal message, which can hold a path', () => {
    expect(failedWriteOf(refused('remove /cache/c1.db: permission denied'))).toBe(MADE_NOTHING);
    expect(failedWriteOf(refused('Internal server error', 'INTERNAL_SERVER_ERROR'))).toBe(MADE_NOTHING);
  });

  it('shows a fixed line for the transport, whose text can name a path', () => {
    expect(failedWriteOf(new CombinedError({ networkError: new Error('dial /run/x.sock') }))).toBe(
      'Local-Server could not be reached.',
    );
  });

  it('shows nothing for a write that took', () => {
    expect(failedWriteOf(refused('Saved, but not read back', 'KUBETAIL_SAVED_UNREAD'))).toBeUndefined();
  });
});
