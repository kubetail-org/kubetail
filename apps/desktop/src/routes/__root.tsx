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

import { CSPProvider } from '@base-ui/react/csp-provider';
import { createRootRoute, Outlet, useRouterState } from '@tanstack/react-router';
import { lazy, Suspense } from 'react';
import { Provider as UrqlProvider } from 'urql';

import { WindowFrame } from '@/components/primitives/window-frame';
import { WindowResizeHandles } from '@/components/primitives/window-resize-handles';
import { ErrorBoundary } from '@/components/shell/error-boundary';
import { FailedWriteNotice } from '@/components/shell/failed-write-notice';
import { ReadyGate } from '@/components/shell/ready-gate';
import { AuthProvider } from '@/lib/auth';
import { ClustersProvider } from '@/lib/clusters';
import { createGraphqlClient } from '@/lib/graphql/client';
import { KubeConfigProvider } from '@/lib/kube-config';
import { LOGS_WINDOW_PATH } from '@/lib/log-windows';
import { ModelsProvider } from '@/lib/models';
import { ThemeProvider } from '@/lib/theme';
import { TimestampSettingsProvider } from '@/lib/timestamp-settings';

const TanStackRouterDevtools =
  import.meta.env.VITE_ROUTER_DEVTOOLS === 'true'
    ? /* v8 ignore start -- a dev-run switch (docs/development-switches.md) the suite runs without */
      lazy(() =>
        import('@tanstack/react-router-devtools').then((res) => ({
          default: res.TanStackRouterDevtools,
        })),
      )
    : /* v8 ignore stop */ () => null;

// One client for the app's lifetime; module-load creation gives routeTree-mounted
// tests the Provider transitively.
const gqlClient = createGraphqlClient();

export const Route = createRootRoute({
  notFoundComponent: NotFound,
  component: RootComponent,
});

export function NotFound() {
  return (
    <div className="container">
      <h1>404</h1>
      <p>Page not found.</p>
    </div>
  );
}

// Providers only — the visual shell lives in the `_app` layout route (`AppLayout`).
// `WindowFrame` wraps everything, loading/error states included.
// `WindowResizeHandles` must stay a sibling, not a child: `WindowFrame`'s
// `contain: paint` would re-anchor and clip its fixed grips.
// See docs/adr/2026-08-09-per-platform-window-chrome.md
//
// `FailedWriteNotice` sits outside the routes, so onboarding and the log windows
// show a failed write too.
//
// `CSPProvider` keeps Base UI from rendering a `<style>` element, which the
// production CSP refuses; `index.css` holds the rule it would carry.
function RootComponent() {
  // A log window's one loading screen is its page's; the app's windows start with the mark.
  const logsWindow = useRouterState({ select: (state) => state.location.pathname === LOGS_WINDOW_PATH });
  return (
    <CSPProvider disableStyleElements>
      <WindowFrame>
        <ThemeProvider>
          <ErrorBoundary>
            <ReadyGate mark={!logsWindow}>
              <UrqlProvider value={gqlClient}>
                {/* Above every read that carries a time; a time drawn before its first frame is in the defaults. */}
                <TimestampSettingsProvider>
                  <AuthProvider>
                    <ClustersProvider>
                      <ModelsProvider>
                        <KubeConfigProvider>
                          <Outlet />
                          <Suspense>
                            <TanStackRouterDevtools />
                          </Suspense>
                        </KubeConfigProvider>
                      </ModelsProvider>
                    </ClustersProvider>
                  </AuthProvider>
                </TimestampSettingsProvider>
              </UrqlProvider>
            </ReadyGate>
          </ErrorBoundary>
        </ThemeProvider>
      </WindowFrame>
      <WindowResizeHandles />
      <FailedWriteNotice />
    </CSPProvider>
  );
}
