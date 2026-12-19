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

import { renderHook } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';

import { SHOWS_OWN_ERROR } from '@/lib/graphql/refusal';

const { execute } = vi.hoisted(() => ({ execute: vi.fn() }));
vi.mock('urql', () => ({ useMutation: () => [{ fetching: false }, execute] }));

const { useMutationShowingOwnError } = await import('./use-mutation-showing-own-error');

describe('useMutationShowingOwnError', () => {
  it('sends every mutation marked as showing its own error, keeping the context it was given', () => {
    const { result } = renderHook(() => useMutationShowingOwnError('mutation Doc { x }'));
    const [state, send] = result.current;
    expect(state).toEqual({ fetching: false });

    void send({ id: 'a' });
    expect(execute).toHaveBeenLastCalledWith({ id: 'a' }, SHOWS_OWN_ERROR);

    void send({ id: 'b' }, { additionalTypenames: ['PermissionRule'] });
    expect(execute).toHaveBeenLastCalledWith(
      { id: 'b' },
      { additionalTypenames: ['PermissionRule'], ...SHOWS_OWN_ERROR },
    );
  });
});
