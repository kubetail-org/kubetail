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

import { Button } from '@kubetail/ui/elements/button';
import { TriangleAlert } from 'lucide-react';

import { VisibleText } from '@/components/primitives/visible-text';
import type { Exclusion } from '@/lib/log-viewer';

type ExcludedWarningProps = {
  excluded: Exclusion[];
  /** Reads the view again from a fresh first page, trying every instance again. */
  onReload: () => void;
};

// A reason the viewer does not know is drawn as it came.
const REASONS = new Map([
  ['denied', 'not allowed to read its log'],
  ['read-failed', 'could not be read'],
]);

const containerOf = ({ namespace, podName, containerName }: Exclusion['stream']) =>
  `${namespace}/${podName}/${containerName}`;

// Names, then why: the server's words, cluster text, drawn as text.
function ExcludedInstance({ stream, reason, message }: Exclusion) {
  const name = `${containerOf(stream)}${stream.previous ? ' (previous)' : ''}`;
  return (
    <li>
      <VisibleText text={name} />: {REASONS.get(reason) ?? reason}
      {message !== '' && (
        <span className="text-muted-foreground">
          {' '}
          (<VisibleText text={message} />)
        </span>
      )}
    </li>
  );
}

/**
 * Stays on screen while the view has left any container instance out: each one and why, and a
 * Reload that tries them all again. It speaks of instances, not containers: a container that
 * restarts is another instance, and its lines show under this warning.
 */
export function ExcludedWarning({ excluded, onReload }: ExcludedWarningProps) {
  const count = excluded.length;
  return (
    <div data-testid="log-excluded" className="flex shrink-0 items-start gap-2 border-b px-3 py-1 text-xs">
      <TriangleAlert aria-hidden className="mt-0.5 size-3.5 shrink-0 text-warning" />
      <div role="status" className="max-h-24 min-w-0 flex-1 overflow-y-auto overscroll-contain">
        <p>
          {count === 1 ? 'One container instance is' : `${count} container instances are`} left out of this view.{' '}
          {count === 1 ? 'Its' : 'Their'} lines won’t show until you reload, but a container that restarts shows again.
        </p>
        <ul>
          {excluded.map((exclusion) => (
            <ExcludedInstance key={exclusion.token} {...exclusion} />
          ))}
        </ul>
      </div>
      <Button type="button" variant="outline" size="xs" onClick={onReload}>
        Reload
      </Button>
    </div>
  );
}
