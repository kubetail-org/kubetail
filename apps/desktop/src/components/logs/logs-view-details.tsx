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
import { AnchorLine } from '@/components/logs/anchor-line';
import { Names, SourceLine } from '@/components/logs/log-source-line';
import type { LogsViewAction } from '@/lib/logs-view';

// What a view's action reads: every source, the filters and where it opens. A log
// window's bar shows it in a popover.
export function LogsViewDetails({ action }: { action: LogsViewAction }) {
  const { sources, filters, anchor, pinToEnd } = action;
  const detail = 'text-xs wrap-break-word text-muted-foreground';
  return (
    <>
      <ul className="text-xs text-muted-foreground">
        {sources.map((source) => (
          <li key={`${source.namespace}/${source.kind}/${source.name}`} className="wrap-break-word">
            <SourceLine source={source} />
          </li>
        ))}
      </ul>
      {filters.map(({ field, values }) => (
        <p key={field} className={detail}>
          {field.toLowerCase()}: <Names names={values} />
        </p>
      ))}
      <p className={detail}>
        <AnchorLine anchor={anchor} />
        {pinToEnd && ', pinned to the end'}
      </p>
    </>
  );
}
