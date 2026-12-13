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

import source from './csp-violation-log.ts?raw';

const MAX_IN_FLIGHT = 8;

const invoke = vi.fn<(command: string, args: { record: unknown }) => Promise<void>>();

function violate(fields: Partial<SecurityPolicyViolationEvent>) {
  document.dispatchEvent(Object.assign(new Event('securitypolicyviolation', { bubbles: true }), fields));
}

beforeAll(async () => {
  window.__TAURI_INTERNALS__ = { invoke };
  await import('./csp-violation-log');
});

beforeEach(() => {
  invoke.mockReset();
  invoke.mockResolvedValue();
});

describe('the CSP violation log', () => {
  it('is a classic script, as the host injects it', () => {
    // oxlint-disable-next-line kubetail/no-restricted-syntax, typescript/no-implied-eval -- parses the script as an engine will, and never calls it
    expect(() => new Function(source)).not.toThrow();
  });

  it('records a violation by its directive and blocked source, and nothing of the page', () => {
    violate({
      effectiveDirective: 'img-src',
      blockedURI: 'https://attacker.example/beacon?pod=payments-7f9c',
      disposition: 'enforce',
      sample: 'payments-7f9c',
      documentURI: 'tauri://localhost/?kubeContext=prod',
    });

    expect(invoke).toHaveBeenCalledTimes(1);
    expect(invoke).toHaveBeenCalledWith('webview_record_error', {
      record: {
        source: 'csp',
        message: 'CSP refused img-src: https://attacker.example',
        context: { directive: 'img-src', blocked: 'https://attacker.example', disposition: 'enforce' },
      },
    });
    expect(JSON.stringify(invoke.mock.calls)).not.toMatch(/payments|prod/);
  });

  it.each([
    ['https://attacker.example/path?q=secret', 'https://attacker.example'],
    ['data:image/png;base64,c2VjcmV0', 'data:'],
    ['blob:tauri://localhost/2b7c', 'blob:'],
    ['inline', 'inline'],
    ['trusted-types-sink', 'trusted-types-sink'],
    ['x'.repeat(100), 'x'.repeat(32)],
  ])('reduces the blocked source %s to %s', (blockedURI, expected) => {
    violate({ effectiveDirective: 'img-src', blockedURI, disposition: 'enforce' });
    expect(invoke.mock.calls[0][1]).toMatchObject({ record: { context: { blocked: expected } } });
  });

  it('drops violations past the in-flight cap, and sends again once one settles', async () => {
    const settle: (() => void)[] = [];
    invoke.mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          settle.push(resolve);
        }),
    );

    for (let i = 0; i <= MAX_IN_FLIGHT; i += 1) violate({ effectiveDirective: 'img-src', blockedURI: 'inline' });
    expect(invoke).toHaveBeenCalledTimes(MAX_IN_FLIGHT);

    settle[0]();
    await vi.waitFor(() => {
      violate({ effectiveDirective: 'img-src', blockedURI: 'inline' });
      expect(invoke).toHaveBeenCalledTimes(MAX_IN_FLIGHT + 1);
    });
    settle.forEach((resolve) => resolve());
  });

  it('swallows a send the host refuses', async () => {
    invoke.mockRejectedValue(new Error('rate limited'));
    const unhandled = vi.fn();
    window.addEventListener('unhandledrejection', unhandled);

    violate({ effectiveDirective: 'img-src', blockedURI: 'inline' });
    await invoke.mock.results[0].value.catch(() => {});

    window.removeEventListener('unhandledrejection', unhandled);
    expect(unhandled).not.toHaveBeenCalled();
  });
});
