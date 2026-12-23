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

// Pathless layout route: wraps chat/dashboard in `AppLayout` so they share the
// sidebar (a log window's page nests under `_logs` instead), behind the
// first-launch onboarding, which only app windows show. Owns the
// window's search params — `cluster` and the dashboard's `resource`, `namespace`
// and `chat` — and `retainSearchParams` carries them across the mode switch, so coming
// back to the dashboard returns to the resource you left.
// See docs/adr/2026-08-09-url-params-as-window-state.md
import { createRoute, retainSearchParams } from '@tanstack/react-router';

import { OnboardingGate } from '@/components/shell/onboarding';
import { AppLayout } from '@/layouts/app-layout';
import type { DashboardResource } from '@/lib/dashboard-resources';
import { ModelsProvider } from '@/lib/models';
import { PermissionModesProvider } from '@/lib/permission-settings';
import { SandboxDefaultsProvider } from '@/lib/sandbox-defaults';
import { Route as rootRoute } from '@/routes/__root';

type AppSearch = { cluster?: string; resource?: DashboardResource; namespace?: string; chat?: string };

export function validateAppSearch(search: Record<string, unknown>): AppSearch {
  return {
    // The window's cluster: its record's `ClusterID`, which the webview never parses.
    ...(typeof search.cluster === 'string' && search.cluster.length > 0 ? { cluster: search.cluster } : {}),
    // The focused kind. Optional (absent resolves to the default without rewriting a
    // bare `/dashboard`) and validated leniently — it may name a dynamic kind, not a
    // closed union.
    ...(typeof search.resource === 'string' && search.resource.length > 0 ? { resource: search.resource } : {}),
    // The dashboard's namespace scope. Absent is every namespace.
    ...(typeof search.namespace === 'string' && search.namespace.length > 0 ? { namespace: search.namespace } : {}),
    // Which chat the dashboard's right-sidebar panel is on. Absent is its recent
    // list; it rides into /chat URLs, where only the dashboard chat's tabs read it.
    ...(typeof search.chat === 'string' && search.chat.length > 0 ? { chat: search.chat } : {}),
  };
}

export const Route = createRoute({
  getParentRoute: () => rootRoute,
  id: 'app',
  validateSearch: validateAppSearch,
  search: { middlewares: [retainSearchParams(['cluster', 'resource', 'namespace', 'chat'])] },
  component: AppRoute,
});

// What a new chat starts with is held here, above every pane that draws a composer.
// The models sit outside the gate, since onboarding reads them too; a log window
// reads none of the three.
function AppRoute() {
  return (
    <ModelsProvider>
      <OnboardingGate>
        <PermissionModesProvider>
          <SandboxDefaultsProvider>
            <AppLayout />
          </SandboxDefaultsProvider>
        </PermissionModesProvider>
      </OnboardingGate>
    </ModelsProvider>
  );
}
