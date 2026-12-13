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

// Storage kinds' columns: kubectl's, with a phase pill where the kind has one.
import { countColumn, kind, labelsText, listColumn, quantityColumn, statusColumn, textColumn } from './common';
import type { KindColumn } from './common';

// kubectl's abbreviations; a mode it lacks is drawn as written.
const ACCESS_MODE: Record<string, string> = {
  ReadWriteOnce: 'RWO',
  ReadOnlyMany: 'ROX',
  ReadWriteMany: 'RWX',
  ReadWriteOncePod: 'RWOP',
};

function accessModes(modes: readonly string[] | undefined): string[] | undefined {
  return modes?.map((m) => (Object.hasOwn(ACCESS_MODE, m) ? ACCESS_MODE[m] : m));
}

type PVBody = {
  spec?: {
    capacity?: { storage?: string };
    accessModes?: string[];
    persistentVolumeReclaimPolicy?: string;
    claimRef?: { namespace?: string; name?: string };
    storageClassName?: string;
    volumeMode?: string;
  };
  status?: { reason?: string };
};

const pvColumns: KindColumn<PVBody>[] = [
  statusColumn('Status', 112),
  quantityColumn('Capacity', 88, (b) => b.spec?.capacity?.storage),
  listColumn('Access modes', 112, (b) => accessModes(b.spec?.accessModes)),
  textColumn('Reclaim policy', 120, (b) => b.spec?.persistentVolumeReclaimPolicy),
  textColumn('Claim', 192, (b) => {
    const c = b.spec?.claimRef;
    return c?.name && (c.namespace ? `${c.namespace}/${c.name}` : c.name);
  }),
  textColumn('Storage class', 136, (b) => b.spec?.storageClassName),
  textColumn('Reason', 136, (b) => b.status?.reason, { hidden: true }),
  textColumn('Volume mode', 112, (b) => b.spec?.volumeMode, { hidden: true }),
];

type PVCBody = {
  spec?: {
    volumeName?: string;
    storageClassName?: string;
    volumeMode?: string;
    resources?: { requests?: { storage?: string } };
  };
  status?: { capacity?: { storage?: string }; accessModes?: string[] };
};

const pvcColumns: KindColumn<PVCBody>[] = [
  statusColumn('Status', 112),
  textColumn('Volume', 192, (b) => b.spec?.volumeName, { mono: true }),
  // What the claim holds; kubectl prints it blank until bound.
  quantityColumn('Capacity', 88, (b) => b.status?.capacity?.storage),
  listColumn('Access modes', 112, (b) => accessModes(b.status?.accessModes)),
  textColumn('Storage class', 136, (b) => b.spec?.storageClassName),
  quantityColumn('Requested', 96, (b) => b.spec?.resources?.requests?.storage, { hidden: true }),
  textColumn('Volume mode', 112, (b) => b.spec?.volumeMode, { hidden: true }),
];

type StorageClassBody = {
  metadata?: { annotations?: Record<string, string> };
  provisioner?: string;
  reclaimPolicy?: string;
  volumeBindingMode?: string;
  allowVolumeExpansion?: boolean;
};

// Both annotations mark the default; the beta one is what older clusters set.
function isDefaultClass(b: StorageClassBody): boolean {
  const a = b.metadata?.annotations;
  return (
    a?.['storageclass.kubernetes.io/is-default-class'] === 'true' ||
    a?.['storageclass.beta.kubernetes.io/is-default-class'] === 'true'
  );
}

// Unset fields read as the API's defaults, as kubectl prints them.
const storageClassColumns: KindColumn<StorageClassBody>[] = [
  textColumn('Default', 72, (b) => (isDefaultClass(b) ? 'Yes' : undefined)),
  textColumn('Provisioner', 200, (b) => b.provisioner, { mono: true }),
  textColumn('Reclaim policy', 120, (b) => b.reclaimPolicy ?? 'Delete'),
  textColumn('Binding mode', 160, (b) => b.volumeBindingMode ?? 'Immediate'),
  textColumn('Expansion', 88, (b) => String(b.allowVolumeExpansion ?? false)),
];

type VolumeAttachmentBody = {
  spec?: { attacher?: string; nodeName?: string; source?: { persistentVolumeName?: string } };
  status?: { attachError?: { message?: string }; detachError?: { message?: string } };
};

const volumeAttachmentColumns: KindColumn<VolumeAttachmentBody>[] = [
  statusColumn('Status', 128),
  textColumn('Attacher', 200, (b) => b.spec?.attacher, { mono: true }),
  textColumn('PV', 192, (b) => b.spec?.source?.persistentVolumeName, { mono: true }),
  textColumn('Node', 128, (b) => b.spec?.nodeName, { mono: true }),
  textColumn('Error', 224, (b) => b.status?.attachError?.message ?? b.status?.detachError?.message, { hidden: true }),
];

type CSIDriverBody = {
  spec?: {
    attachRequired?: boolean;
    podInfoOnMount?: boolean;
    storageCapacity?: boolean;
    requiresRepublish?: boolean;
    tokenRequests?: { audience?: string }[];
    volumeLifecycleModes?: string[];
  };
};

const csiDriverColumns: KindColumn<CSIDriverBody>[] = [
  textColumn('Attach required', 120, (b) => String(b.spec?.attachRequired ?? true)),
  textColumn('Pod info on mount', 136, (b) => String(b.spec?.podInfoOnMount ?? false)),
  textColumn('Storage capacity', 128, (b) => String(b.spec?.storageCapacity ?? false)),
  listColumn('Modes', 160, (b) => b.spec?.volumeLifecycleModes ?? ['Persistent']),
  listColumn('Token requests', 160, (b) => b.spec?.tokenRequests?.map((t) => t.audience), {
    hidden: true,
  }),
  textColumn('Requires republish', 136, (b) => String(b.spec?.requiresRepublish ?? false), {
    hidden: true,
  }),
];

type CSINodeBody = { spec?: { drivers?: { name?: string }[] } };

const csiNodeColumns: KindColumn<CSINodeBody>[] = [
  countColumn('Drivers', 72, (b) => b.spec?.drivers?.length ?? 0),
  listColumn('Driver names', 224, (b) => b.spec?.drivers?.map((d) => d.name), {
    hidden: true,
    mono: true,
  }),
];

// Its fields sit at the top level, with no spec.
type CSIStorageCapacityBody = { storageClassName?: string; capacity?: string; maximumVolumeSize?: string };

const csiStorageCapacityColumns: KindColumn<CSIStorageCapacityBody>[] = [
  textColumn('Storage class', 136, (b) => b.storageClassName),
  quantityColumn('Capacity', 88, (b) => b.capacity),
  quantityColumn('Maximum volume size', 152, (b) => b.maximumVolumeSize, { hidden: true }),
];

type VolumeAttributesClassBody = { driverName?: string; parameters?: Record<string, string> };

const volumeAttributesClassColumns: KindColumn<VolumeAttributesClassBody>[] = [
  textColumn('Driver', 192, (b) => b.driverName, { mono: true }),
  textColumn('Parameters', 224, (b) => labelsText(b.parameters), {
    hidden: true,
    mono: true,
  }),
];

const STORAGE = 'storage.k8s.io/v1';

export const storageKinds = [
  kind('v1', 'persistentvolumes', pvColumns),
  kind('v1', 'persistentvolumeclaims', pvcColumns),
  kind(STORAGE, 'storageclasses', storageClassColumns),
  kind(STORAGE, 'volumeattachments', volumeAttachmentColumns),
  kind(STORAGE, 'csidrivers', csiDriverColumns),
  kind(STORAGE, 'csinodes', csiNodeColumns),
  kind(STORAGE, 'csistoragecapacities', csiStorageCapacityColumns),
  kind(STORAGE, 'volumeattributesclasses', volumeAttributesClassColumns),
];
