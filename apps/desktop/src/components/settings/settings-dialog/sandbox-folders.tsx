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

// The Sandbox pane's Folders: what a sandboxed command can read or write, in
// collapsible groups. A folder name is text the user's shell or hand produced,
// so it is drawn through VisibleText with its whitespace kept and the trailing
// spelled: a change approves the folder drawn.
import { Collapsible } from '@base-ui/react/collapsible';
import { Button } from '@kubetail/ui/elements/button';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@kubetail/ui/elements/select';
import { ChevronRight } from 'lucide-react';
import { type ReactNode, useState } from 'react';

import { VisibleText } from '@/components/primitives/visible-text';
import { FolderGrantForm } from '@/components/settings/folder-grant-form';
import type { FolderAccess } from '@/gql/graphql';
import { useFolderBoundariesStateWatch } from '@/lib/folder-boundaries';
import { type FolderGrant, useFolderGrantMutations, useFolderGrantsStateWatch } from '@/lib/folder-grants';
import { isMacOS } from '@/lib/platform';
import type { SandboxPath } from '@/lib/sandbox-path';
import { useSandboxReads } from '@/lib/sandbox-reads';

import { FolderRow } from './folder-row';
import { Group, InfoPopover } from './group';

// The folders macOS's privacy control guards for the app, under the home.
const PRIVATE_FOLDERS = ['Documents', 'Desktop', 'Downloads'];

// guardedByMacOS reports whether path lies inside one of the home's private
// folders, where macOS may ask the user before Kubetail reaches it.
function guardedByMacOS(path: string, home: string | undefined): boolean {
  return (
    home !== undefined &&
    PRIVATE_FOLDERS.some((name) => path.startsWith(`${home}/${name}/`) || path === `${home}/${name}`)
  );
}

export function SandboxFolderGroups({ path }: { path: SandboxPath }) {
  const always = useFolderGrantsStateWatch()?.always;
  const boundaries = useFolderBoundariesStateWatch();
  const { granting, revoking, revokeError, grant, revoke } = useFolderGrantMutations();
  // A watch apart, so a stalled mount that fails it leaves the grants drawn.
  const reads = useSandboxReads();
  const [adding, setAdding] = useState(false);
  const home = boundaries?.wide?.[0];
  // The folders a command reads through the PATH; the PATH card edits it.
  const searched = path.folders?.filter((folder) => folder.searched);
  // One row per folder a toolchain location looks in, read or not.
  const toolchainFolders = reads?.toolchains.flatMap(({ name, folders, read }) =>
    folders.map((dir) => ({ name, dir, isRead: read.includes(dir) })),
  );
  const loginCount = reads && reads.startup.length + reads.startupSuggestions.length;

  return (
    <Group
      title="Folders"
      lede="Everything a sandboxed command can read or write, besides the chat's own workspace. A chat can grant more for itself."
      info={<ClosedFolders never={boundaries?.never} closed={boundaries?.closed} />}
      action={
        <Button variant="outline" size="sm" onClick={() => setAdding(true)}>
          Add folder
        </Button>
      }
    >
      {adding && (
        <FolderGrantForm
          durations={['Always']}
          submitLabel="Add"
          onGranted={() => setAdding(false)}
          onCancel={() => setAdding(false)}
        />
      )}
      <div className="divide-y overflow-hidden rounded-lg border">
        <FolderGroup label="Custom" count={always?.length} footer={revokeError}>
          {always?.map((folder) => (
            <GrantedFolder
              key={folder.id}
              folder={folder}
              home={home}
              busy={revoking.has(folder.id)}
              onAccess={(access) => grant(folder.path, access, false)}
              onRemove={() => revoke(folder.id, false)}
            />
          ))}
        </FolderGroup>
        <FolderGroup label="PATH" count={searched?.length} readOnly>
          {searched?.map((folder) => (
            // No two searched folders share the folder they lead to.
            <FolderRow key={folder.target ?? folder.path} dir={folder.target ?? folder.path}>
              {folder.shared && <p className="text-muted-foreground">shared with its group</p>}
            </FolderRow>
          ))}
        </FolderGroup>
        <FolderGroup label="Tools" count={toolchainFolders?.length} readOnly>
          {toolchainFolders?.map(({ name, dir, isRead }) => (
            // No two locations look in the same folder.
            <FolderRow key={dir} dir={dir} muted={!isRead}>
              <p className="text-muted-foreground" data-testid="toolchain">
                <VisibleText text={name} />
                {` · ${isRead ? 'read' : 'not found or closed'}`}
              </p>
            </FolderRow>
          ))}
        </FolderGroup>
        <FolderGroup label="Shell" count={reads?.shell.length} readOnly>
          {reads?.shell.map((dir) => (
            <FolderRow key={dir} dir={dir} />
          ))}
        </FolderGroup>
        <FolderGroup
          label="Login shell"
          count={loginCount}
          readOnly
          note="Your login shell reads these, and the read-only folders under Custom that no read-and-write folder overlaps. It reads nothing else as it starts: a startup line that reads another folder gets nothing until you add that folder, read only."
        >
          {reads?.startup.map((dir) => (
            <FolderRow key={dir} dir={dir} />
          ))}
          {reads?.startupSuggestions.map((dir) => (
            <FolderRow
              key={dir}
              dir={dir}
              muted
              control={
                <Button size="sm" variant="outline" disabled={granting} onClick={() => grant(dir, 'Read', false)}>
                  Add
                </Button>
              }
            >
              <p className="text-muted-foreground">a startup file links here; only that file is read</p>
            </FolderRow>
          ))}
        </FolderGroup>
        <FolderGroup label="System" count={reads?.system.length} readOnly defaultOpen={false}>
          {reads?.system.map((dir) => (
            <FolderRow key={dir} dir={dir} />
          ))}
        </FolderGroup>
      </div>
    </Group>
  );
}

function ClosedFolders({ never, closed }: { never: string[] | null | undefined; closed: string[] | null | undefined }) {
  return (
    <InfoPopover label="Closed folders">
      <p>These stay closed even when you grant a folder above them, like your home.</p>
      <PathList label="Never, not even a folder inside" paths={never ?? []}>
        Also Kubetail&apos;s own data.
      </PathList>
      <PathList label="Only a folder inside can be granted" paths={closed ?? []} />
      <p>No folder that holds other users&apos; homes can be granted; a folder inside one can.</p>
    </InfoPopover>
  );
}

function PathList({ label, paths, children }: { label: string; paths: string[]; children?: ReactNode }) {
  return (
    <div className="flex flex-col gap-1">
      <p className="font-medium text-muted-foreground">{label}</p>
      {children && <p className="text-muted-foreground">{children}</p>}
      <ul aria-label={label} className="font-mono">
        {paths.map((p) => (
          <li key={p} className="break-all whitespace-pre-wrap">
            <VisibleText text={p} trailing="end" />
          </li>
        ))}
      </ul>
    </div>
  );
}

function FolderGroup({
  label,
  count,
  readOnly = false,
  defaultOpen = true,
  note,
  footer,
  children,
}: {
  label: string;
  /** Undefined until the sidecar has answered, and while the watch reconnects. */
  count: number | undefined;
  readOnly?: boolean;
  defaultOpen?: boolean;
  /** What the group's folders are for, above them. */
  note?: string;
  footer?: string | null;
  children: ReactNode;
}) {
  return (
    <Collapsible.Root defaultOpen={defaultOpen} render={<section />}>
      <div className="flex items-center gap-2 bg-muted px-4 py-1.5 text-xs text-muted-foreground">
        <Collapsible.Trigger className="group flex flex-1 items-center gap-1.5 outline-none focus-visible:underline">
          <ChevronRight className="size-3.5 transition-transform group-data-panel-open:rotate-90" aria-hidden />
          {count === undefined ? label : `${label} · ${count}`}
        </Collapsible.Trigger>
        {readOnly && <span>Read only</span>}
      </div>
      <Collapsible.Panel>
        {note && <p className="border-t px-4 py-2 text-xs text-muted-foreground">{note}</p>}
        <ul className="divide-y border-t">{children}</ul>
        {footer && <p className="border-t px-4 py-2 text-xs text-destructive">{footer}</p>}
      </Collapsible.Panel>
    </Collapsible.Root>
  );
}

function GrantedFolder({
  folder,
  home,
  busy,
  onAccess,
  onRemove,
}: {
  folder: FolderGrant;
  home: string | undefined;
  busy: boolean;
  onAccess: (access: FolderAccess) => void;
  onRemove: () => void;
}) {
  const { path, access, refusal } = folder;
  return (
    <FolderRow
      dir={path}
      control={
        <>
          <Select value={access} onValueChange={(v) => onAccess(v as FolderAccess)} disabled={busy}>
            <SelectTrigger size="sm" className="w-36">
              <SelectValue>{(v) => (v === 'Write' ? 'Read and write' : 'Read')}</SelectValue>
            </SelectTrigger>
            <SelectContent alignItemWithTrigger={false}>
              <SelectItem value="Read">Read</SelectItem>
              <SelectItem value="Write">Read and write</SelectItem>
            </SelectContent>
          </Select>
          <Button size="sm" variant="ghost" disabled={busy} onClick={onRemove}>
            Remove
          </Button>
        </>
      }
    >
      {refusal && (
        <p className="text-muted-foreground">
          <VisibleText text={refusal} />
        </p>
      )}
      {isMacOS() && guardedByMacOS(path, home) && (
        <p className="text-muted-foreground">macOS may ask you to let Kubetail reach this folder.</p>
      )}
    </FolderRow>
  );
}
