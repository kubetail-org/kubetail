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

// An object's YAML in a dialog, live: the body as the cache holds it, line-numbered, with
// Copy. It watches the object's kind itself, while it is open.
import { Button } from '@kubetail/ui/elements/button';
import { Spinner } from '@kubetail/ui/elements/spinner';
import { cn } from '@kubetail/ui/lib/utils';
import { Copy, X } from 'lucide-react';
import { memo, useState } from 'react';
import type { ReactNode } from 'react';

import { DialogClose, DialogDescription, DialogTitle, PanelDialog } from '@/components/primitives/dialog';
import { HighlightedText } from '@/components/primitives/highlighted-text';
import { VisibleText } from '@/components/primitives/visible-text';
import { copyToClipboard } from '@/lib/clipboard';
import type { ObjectRef } from '@/lib/object-actions';
import { useObjectYaml } from '@/lib/object-yaml';
import type { ObjectYaml } from '@/lib/object-yaml';
import { visibleTitle } from '@/lib/visible-text';

// Keys and their punctuation in the foreground, values in primary. Utilities, so they win
// over the chat's code colours, which sit in the components layer.
const YAML_COLOURS =
  'text-foreground [&_.hljs-attr]:text-foreground [&_.hljs-bullet]:text-foreground ' +
  '[&_.hljs-string]:text-primary [&_.hljs-number]:text-primary [&_.hljs-literal]:text-primary ' +
  '[&_.hljs-type]:text-primary [&_.hljs-meta]:text-primary [&_.hljs-keyword]:text-primary';

type ObjectYamlDialogProps = {
  // The object whose YAML shows; none closes the dialog.
  object: ObjectRef | undefined;
  onClose: () => void;
};

export function ObjectYamlDialog({ object, onClose }: ObjectYamlDialogProps) {
  // The last object shown, so the dialog keeps its content through its close animation.
  const [last, setLast] = useState(object);
  if (object && object !== last) setLast(object);
  return (
    <PanelDialog
      open={object !== undefined}
      // It has no trigger, so it only ever asks to close.
      onOpenChange={onClose}
      className="h-165 w-220 flex-col bg-popover sm:max-w-[calc(100%-2rem)]"
    >
      {last && <Body key={last.uid} object={last} />}
    </PanelDialog>
  );
}

function Body({ object }: { object: ObjectRef }) {
  const body = useObjectYaml(object);
  const { yaml } = body;
  return (
    <>
      <div className="flex items-center gap-2 border-b py-3.5 pr-3 pl-5">
        <div className="flex min-w-0 flex-1 flex-col gap-0.5">
          <DialogTitle
            className="truncate font-mono text-[15px] font-medium text-foreground"
            title={visibleTitle(object.name)}
          >
            <VisibleText text={object.name} />
          </DialogTitle>
          <DialogDescription className="truncate text-xs text-muted-foreground">
            <VisibleText text={object.kind} />
            {object.namespace && (
              <>
                {' · '}
                <VisibleText text={object.namespace} />
              </>
            )}
            {DESCRIPTION[body.state]}
          </DialogDescription>
        </div>
        <Button
          type="button"
          variant="outline"
          className="h-[34px] gap-1.5 bg-transparent py-1.5 pr-3 pl-2.5 text-[13px] font-medium dark:bg-transparent"
          disabled={yaml === undefined}
          onClick={() => yaml !== undefined && copyToClipboard(yaml)}
        >
          <Copy className="size-3.5" aria-hidden />
          Copy
        </Button>
        <DialogClose
          aria-label="Close"
          render={<Button type="button" variant="ghost" size="icon" className="size-8" />}
        >
          <X className="size-4" aria-hidden />
        </DialogClose>
      </div>
      {yaml === undefined ? <Note body={body} /> : <MemoCode yaml={yaml} />}
      <div className="flex items-center gap-2 border-t px-5 py-2.5 text-xs text-muted-foreground">
        <Status kind={object.kind} body={body} />
        <span className="ml-auto truncate">As cached: managed fields left out, Secret values redacted</span>
      </div>
    </>
  );
}

// What the header says of the YAML in each state.
const DESCRIPTION: Record<ObjectYaml['state'], string> = {
  'no-cache': ' · YAML',
  loading: ' · YAML',
  missing: ' · YAML',
  reconnecting: ' · YAML',
  failed: ' · YAML · unavailable',
  live: ' · YAML · live',
  deleted: ' · YAML · deleted',
};

function Note({ body }: { body: ObjectYaml }) {
  if (body.state === 'no-cache') return <NoteBox>No synced cache for this cluster.</NoteBox>;
  if (body.state === 'missing') return <NoteBox>This object is no longer in the cluster.</NoteBox>;
  if (body.state === 'failed') return <NoteBox>Couldn’t read this object from the cache.</NoteBox>;
  return (
    <NoteBox>
      <Spinner size="sm" />
      Loading…
    </NoteBox>
  );
}

function Code({ yaml }: { yaml: string }) {
  // The body ends in a newline, which draws no line of its own.
  const text = yaml.replace(/\n$/, '');
  const numbers = Array.from({ length: text.split('\n').length }, (_, i) => i + 1).join('\n');
  return (
    // The numbers and the code scroll as one, so they stay aligned.
    <div
      // oxlint-disable-next-line jsx-a11y/no-noninteractive-tabindex -- focusable so the arrow and page keys scroll it
      tabIndex={0}
      role="region"
      aria-label="YAML"
      className="min-h-0 flex-1 overflow-auto bg-muted py-3 pr-4 font-mono text-xs/5 outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset"
    >
      <div className="flex w-max min-w-full">
        <pre aria-hidden className="w-10 shrink-0 text-right text-muted-foreground select-none">
          {numbers}
        </pre>
        <pre className={cn('pl-4 whitespace-pre', YAML_COLOURS)}>
          <code>
            <HighlightedText lang="yaml" text={text} />
          </code>
        </pre>
      </div>
    </div>
  );
}

// Memoized on the text, as the watch rerenders the dialog for every object of the kind.
const MemoCode = memo(Code);

function Status({ kind, body }: { kind: string; body: ObjectYaml }) {
  if (body.yaml === undefined) return null;
  if (body.state === 'deleted') {
    return (
      <Line dot="bg-destructive" className="text-destructive">
        Deleted · its last version
      </Line>
    );
  }
  if (body.state === 'reconnecting')
    return <Line dot="bg-muted-foreground">Reconnecting · showing the last version</Line>;
  return (
    <Line dot="bg-success">
      Live · updates as the <VisibleText text={kind.toLowerCase()} /> changes
    </Line>
  );
}

function Line({ dot, className, children }: { dot: string; className?: string; children: ReactNode }) {
  return (
    <span className={cn('flex min-w-0 items-center gap-2', className)}>
      <span aria-hidden className={cn('size-1.5 shrink-0 rounded-full', dot)} />
      <span className="truncate">{children}</span>
    </span>
  );
}

function NoteBox({ children }: { children: ReactNode }) {
  return (
    <div className="flex min-h-0 flex-1 items-center justify-center gap-2 bg-muted p-4 text-sm text-muted-foreground">
      {children}
    </div>
  );
}
