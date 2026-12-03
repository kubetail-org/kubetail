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

// The Sandbox pane's Import from shell: what the login shell exports that
// Kubetail may add to every cluster's variables for sandboxed commands, none
// ticked. It reads the shell each time it opens. Each name is the user's text,
// drawn through VisibleText; each value is masked until shown (MaskedValue).
import { Button } from '@kubetail/ui/elements/button';
import { Checkbox } from '@kubetail/ui/elements/checkbox';
import { useEffect, useId, useRef, useState } from 'react';

import { Dialog } from '@/components/primitives/dialog';
import { MaskedValue } from '@/components/primitives/masked-value';
import { VisibleText } from '@/components/primitives/visible-text';
import { useEnvVarImport } from '@/lib/env-vars';

type Props = {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  /** Called once an import is taken, before the dialog closes. */
  onImported: () => void;
};

export function SandboxShellImport({ open, onOpenChange, onImported }: Props) {
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title="Import from shell"
      description="Variables your login shell exports, for every cluster's sandboxed commands. Any command can print a variable, so the model can read it: import a credential only if you mean commands to use it. Kubetail leaves out what a sandboxed command may not have, and what you have set for every cluster."
    >
      <p className="text-xs text-muted-foreground">
        Shell startup reads only the places under Folders, Login shell. If your startup files load scripts from another
        folder, add it read-only for Always, then import again.
      </p>
      {/* Mounted while open, so each opening reads the shell again. */}
      {open && <Candidates onClose={() => onOpenChange(false)} onImported={onImported} />}
    </Dialog>
  );
}

function Candidates({ onClose, onImported }: { onClose: () => void; onImported: () => void }) {
  const { candidates, loadError, importing, readValue, importNames } = useEnvVarImport();
  const [picked, setPicked] = useState<string[]>([]);
  const [refusal, setRefusal] = useState<string | null>(null);
  const id = useId();
  // An import outlives the opening that sent it when the dialog is dismissed
  // mid-flight; its end must not close a later opening.
  const mounted = useRef(true);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  const toggle = (name: string, checked: boolean) =>
    setPicked((names) => (checked ? [...names, name] : names.filter((n) => n !== name)));

  const submit = async () => {
    const answer = await importNames(picked);
    if (answer === null) onImported();
    if (!mounted.current) return;
    setRefusal(answer);
    if (answer === null) onClose();
  };

  return (
    <div className="flex flex-col gap-3">
      {loadError && (
        <p className="text-sm text-destructive">
          <VisibleText text={loadError} />
        </p>
      )}
      {!loadError && candidates === undefined && <p className="text-sm text-muted-foreground">Reading your shell…</p>}
      {candidates?.length === 0 && (
        <p className="text-sm text-muted-foreground">Your shell exports nothing Kubetail can add.</p>
      )}
      {candidates && candidates.length > 0 && (
        <ul className="divide-y rounded-lg border" aria-label="From your shell">
          {candidates.map((v, i) => (
            <li key={v.name} className="flex items-start gap-2 px-3 py-1.5">
              <Checkbox
                id={`${id}-${i}`}
                checked={picked.includes(v.name)}
                onCheckedChange={(checked) => toggle(v.name, checked)}
                disabled={importing}
              />
              <span className="font-mono text-xs break-all whitespace-pre-wrap">
                <label htmlFor={`${id}-${i}`}>
                  <VisibleText text={v.name} trailing="end" />
                </label>
                <span className="text-muted-foreground">=</span>
                <MaskedValue name={v.name} read={() => readValue(v.name)} disabled={importing} />
              </span>
            </li>
          ))}
        </ul>
      )}
      {refusal && (
        <p className="text-sm text-destructive">
          <VisibleText text={refusal} />
        </p>
      )}
      <div className="flex justify-end gap-2">
        <Button variant="outline" disabled={importing} onClick={onClose}>
          Cancel
        </Button>
        <Button disabled={picked.length === 0 || importing} onClick={() => void submit()}>
          Import
        </Button>
      </div>
    </div>
  );
}
