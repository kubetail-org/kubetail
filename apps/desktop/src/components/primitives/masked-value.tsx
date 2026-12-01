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
import { Eye, EyeOff } from 'lucide-react';
import { useState } from 'react';

import { VisibleText } from '@/components/primitives/visible-text';
import { SMALL_ICON_STROKE } from '@/lib/control-style';
import { errorMessage, reportError } from '@/lib/error-bus';

// Any value may be a credential, and no test tells which, so every one is
// masked until the user shows it. The mask has a fixed length, so it does not
// tell the value's.
export const MASK = '••••••••';

// What a read that throws shows. A reader answers its own refusal as `error`,
// so a throw is a bug, reported to the host's log.
export const UNREADABLE = 'The value could not be read.';

type Shown = { value: string } | { error: string };

// A value, masked, with a button that reads it and shows it. Hide drops it,
// so the page holds a value only while it is shown. `name` labels the button.
// A shown value or error is drawn through VisibleText.
export function MaskedValue({
  name,
  read,
  disabled = false,
}: {
  name: string;
  read: () => Promise<Shown>;
  disabled?: boolean;
}) {
  const [shown, setShown] = useState<Shown | null>(null);
  const [reading, setReading] = useState(false);
  const visible = shown !== null && 'value' in shown;

  const toggle = async () => {
    if (visible) {
      setShown(null);
      return;
    }
    setReading(true);
    try {
      setShown(await read());
    } catch (err) {
      setShown({ error: UNREADABLE });
      reportError({ source: 'render', message: errorMessage(err), cause: err });
    } finally {
      setReading(false);
    }
  };

  const Icon = visible ? EyeOff : Eye;
  return (
    <>
      {visible ? <VisibleText text={shown.value} trailing="edges" /> : MASK}
      <Button
        type="button"
        variant="ghost"
        size="icon-xs"
        aria-label={`${visible ? 'Hide' : 'Show'} the value of ${name}`}
        aria-pressed={visible}
        disabled={disabled || reading}
        className="ml-1 align-middle"
        onClick={() => void toggle()}
      >
        <Icon aria-hidden="true" strokeWidth={SMALL_ICON_STROKE} />
      </Button>
      {shown !== null && 'error' in shown && (
        <span className="ml-1 font-sans text-destructive">
          <VisibleText text={shown.error} />
        </span>
      )}
    </>
  );
}
