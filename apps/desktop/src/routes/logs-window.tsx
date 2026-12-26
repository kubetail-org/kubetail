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

// A log window's page, the path the host loads into every `logs-N` window. Its URL
// holds the grep and the filters the user applied, so a reload keeps them. See
// docs/adr/2026-12-26-keep-what-the-user-applies-in-a-log-window-in-its-url.md
import { createRoute } from '@tanstack/react-router';

import { LogsWindow } from '@/components/logs/log-window';
import { parseViewFilters } from '@/lib/log-source-filter';
import type { ViewFilter } from '@/lib/log-source-filter';
import { LOGS_WINDOW_PATH } from '@/lib/log-windows';
import { Route as logsRoute } from '@/routes/_logs';

type LogsWindowSearch = { grep?: string; filters?: ViewFilter[] };

export function validateLogsWindowSearch(search: Record<string, unknown>): LogsWindowSearch {
  // The router merges this over the parsed search, so a grep that is not a string is
  // cleared here, not left out. An empty one is kept: it clears the action's.
  return {
    grep: typeof search.grep === 'string' ? search.grep : undefined,
    filters: parseViewFilters(search.filters),
  };
}

export const Route = createRoute({
  getParentRoute: () => logsRoute,
  path: LOGS_WINDOW_PATH,
  validateSearch: validateLogsWindowSearch,
  component: LogsWindowRoute,
});

function LogsWindowRoute() {
  const { grep, filters } = Route.useSearch();
  const navigate = Route.useNavigate();
  // Replaced, so Back and Forward don't step through greps or filters.
  const keep = (search: LogsWindowSearch) =>
    void navigate({ search: (prev) => ({ ...prev, ...search }), replace: true });
  return (
    <LogsWindow
      grep={grep}
      onGrepApplied={(next) => keep({ grep: next })}
      filters={filters}
      onFiltersApplied={(next) => keep({ filters: next.length > 0 ? next : undefined })}
    />
  );
}
