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

// The host injects this file as written into every window, before the page
// loads (`webview_log::CSP_VIOLATION_SCRIPT`), so a load the CSP refuses is
// logged even when the bundle never starts. Nothing imports it. It is a classic
// script: no import, no export and no type syntax.

(function () {
  const MAX_KEYWORD_CHARS = 32;
  // Sends in flight before records are dropped: the frontend's share of
  // bounding what crosses IPC. The host applies its own caps and rate limits.
  const MAX_IN_FLIGHT = 8;
  let inFlight = 0;

  window.addEventListener(
    'securitypolicyviolation',
    (event) => {
      if (inFlight >= MAX_IN_FLIGHT) return;

      // What the violation blocked, without page content: a URL's origin, a
      // scheme alone where there is no origin (`data:`, `blob:`), or the engine's
      // keyword (`inline`, `eval`, `trusted-types-sink`).
      let blocked;
      try {
        const url = new URL(event.blockedURI);
        blocked = url.origin === 'null' ? url.protocol : url.origin;
      } catch {
        blocked = event.blockedURI.slice(0, MAX_KEYWORD_CHARS);
      }

      // The sample and the document's URL are left out: either can hold cluster text.
      const record = {
        source: 'csp',
        message: `CSP refused ${event.effectiveDirective}: ${blocked}`,
        context: { directive: event.effectiveDirective, blocked, disposition: event.disposition },
      };

      inFlight += 1;
      window.__TAURI_INTERNALS__
        .invoke('webview_record_error', { record })
        .catch(() => {})
        .finally(() => {
          inFlight -= 1;
        });
    },
    // In the capture phase, ahead of any listener the page adds.
    true,
  );
})();
