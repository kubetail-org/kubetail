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

// Generic per-kind object table, over the rows its page reads from
// `useClusterCachedDataObjects`. Universal columns (Namespace?/Name/Age) plus kubectl-style
// extras from the `columns/` registry, then the row's actions, in a card with a footer; or,
// with an object open, a list of the same rows beside that object's detail.
// The states render distinctly — not-synced note, connecting spinner, empty snapshot, live
// table — mirroring `EventsTable`.
import { Spinner } from '@kubetail/ui/elements/spinner';
import { Tabs, TabsList, TabsTrigger } from '@kubetail/ui/elements/tabs';
import { cn } from '@kubetail/ui/lib/utils';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';

import { Age, ageSortValue, timestampMs } from '@/components/dashboard/age';
import { ColumnPicker } from '@/components/dashboard/column-picker';
import { IncidentMarker } from '@/components/dashboard/incident-marker';
import { ListPane } from '@/components/dashboard/list-pane';
import { TALL_ROW } from '@/components/dashboard/row-size';
import { TABLE_CELLS, TABLE_HEADER } from '@/components/dashboard/table-style';
import { VirtualTable } from '@/components/dashboard/virtual-table';
import type { TableSort, VirtualColumn } from '@/components/dashboard/virtual-table';
import { SearchBox } from '@/components/primitives/text-entry';
import { VisibleText } from '@/components/primitives/visible-text';
import type { DashboardStatusTab } from '@/gql/graphql';
import type { ClusterCachedDataObject, StatusVerdict } from '@/lib/cluster-cached-data-objects';
import { TONE, VERDICT_TONE } from '@/lib/cluster-health';
import type { PrinterColumn } from '@/lib/dashboard-resources';
import { useShowDashboardControls } from '@/lib/dashboard-view';
import { hasSnapshot, snapshotState } from '@/lib/graphql/use-folded-subscription';
import type { SubscriptionPhase } from '@/lib/graphql/use-folded-subscription';
import type { ObjectAction } from '@/lib/object-actions';
import { matchesFilter } from '@/lib/object-filter';
import type { ObjectIncidents } from '@/lib/object-incidents';
import { ownerOf } from '@/lib/object-owner';
import { sortRows } from '@/lib/sort-rows';
import { arrange, useTableColumns } from '@/lib/table-columns';

import { actionsColumn } from './actions';
import { columnsForKind, statusForKind, verdictForKind } from './columns';
import type { ObjectColumn } from './columns';
import { ObjectDetail } from './detail';
import { ObjectsList } from './list';

export type ObjectsTableProps = {
  apiVersion: string;
  resource: string;
  kind: string;
  // The kind's plural, for the footer.
  label: string;
  namespaced: boolean;
  // A CRD's declared columns, off the kinds watch. Empty for a built-in, and for a kind whose
  // hand-written registry entry wins anyway.
  printerColumns?: readonly PrinterColumn[];
  // The watch's rows, already filtered to `namespace`.
  objects: ClusterCachedDataObject[];
  active: boolean;
  phase: SubscriptionPhase;
  // The namespace the rows are filtered to, if any.
  namespace?: string;
  onAction: (action: ObjectAction, object: ClusterCachedDataObject) => void;
  // The actions that cannot run yet, drawn disabled in each row's menu and the detail.
  disabledActions?: readonly ObjectAction[];
  // The object open in the detail, and the press that opens one or, with none, closes it.
  openUid?: string;
  onOpen: (uid: string | undefined) => void;
  // Each object's open monitor incidents, marked beside its status.
  incidentsOf?: ObjectIncidents;
};

const NO_COLUMNS: readonly PrinterColumn[] = [];
const NO_ACTIONS: readonly ObjectAction[] = [];

const rowKey = (o: ClusterCachedDataObject) => o.uid;

const NAMESPACE_COLUMN: VirtualColumn<ClusterCachedDataObject> = {
  key: 'namespace',
  header: 'Namespace',
  className: 'truncate',
  width: 160,
  sortValue: (o) => o.namespace,
  cell: (o) => (
    <span className="text-xs text-muted-foreground" title={o.namespace}>
      <VisibleText text={o.namespace} />
    </span>
  ),
};

// Takes the width the sized columns leave: the name over the workload that owns it. Each
// line truncates, with the full one on hover.
const NAME_COLUMN: VirtualColumn<ClusterCachedDataObject> = {
  key: 'name',
  header: 'Name',
  className: 'truncate',
  minWidth: 240,
  sortValue: (o) => o.name,
  cell: (o) => {
    const owner = ownerOf(o.rawJSON);
    return (
      <>
        <div className="truncate font-mono text-xs text-primary" title={o.name}>
          <VisibleText text={o.name} />
        </div>
        {owner && (
          <div className="truncate text-xs text-muted-foreground" title={owner}>
            <VisibleText text={owner} />
          </div>
        )}
      </>
    );
  },
};

function createdMs(o: ClusterCachedDataObject): number {
  return timestampMs(o.creationTimestamp);
}

const AGE_COLUMN: VirtualColumn<ClusterCachedDataObject> = {
  key: 'age',
  header: 'Age',
  className: 'tabular-nums',
  width: 64,
  sortValue: (o) => ageSortValue(createdMs(o)),
  cell: (o) => <Age ms={createdMs(o)} />,
};

// The marker's button and the gap before it.
const MARKER_WIDTH = 28;

// A status column whose cell marks the object's open incidents beside its status. Every row
// keeps the marker's room, so one appearing moves nothing; a row with none draws the cell alone.
function withIncidentMarker(column: ObjectColumn, incidentsOf: ObjectIncidents): ObjectColumn {
  return {
    ...column,
    width: column.width + MARKER_WIDTH,
    cell: (o) => {
      const incidents = incidentsOf(o);
      if (incidents.length === 0) return column.cell(o);
      return (
        <span className="flex items-center gap-1">
          <span className="min-w-0">{column.cell(o)}</span>
          <IncidentMarker incidents={incidents} />
        </span>
      );
    },
  };
}

// Name is never hidden: it is the row.
function isShown(c: VirtualColumn<ClusterCachedDataObject>, choices: Readonly<Record<string, boolean>>): boolean {
  return c === NAME_COLUMN || (choices[c.key] ?? !c.hiddenByDefault);
}

// The status tabs, in order, for a kind whose objects have a verdict.
type Bucket = 'all' | StatusVerdict;
const BUCKETS: readonly Bucket[] = ['all', 'ok', 'failing', 'pending', 'paused'];
const BUCKET_LABEL: Record<Bucket, string> = {
  all: 'All',
  ok: 'Healthy',
  failing: 'Failing',
  pending: 'Pending',
  paused: 'Paused',
};
// Each tab as a dashboard chat's send names it.
const BUCKET_TAB: Record<Bucket, DashboardStatusTab> = {
  all: 'ALL',
  ok: 'OK',
  failing: 'FAILING',
  pending: 'PENDING',
  paused: 'PAUSED',
};

export function ObjectsTable({
  apiVersion,
  resource,
  kind,
  label,
  namespaced,
  printerColumns = NO_COLUMNS,
  objects,
  active,
  phase,
  namespace,
  onAction,
  disabledActions = NO_ACTIONS,
  openUid,
  onOpen,
  incidentsOf,
}: ObjectsTableProps) {
  const gvr = useMemo(() => ({ apiVersion, resource }), [apiVersion, resource]);
  // Under a namespace every row would repeat it.
  const showNamespace = namespaced && namespace === undefined;
  // Kind-specific columns between Name and Age; [] when neither the registry nor the kind
  // itself declares any. Memoized so the sort below reruns only on new rows or a new sort.
  const defaultColumns = useMemo(
    () => [
      ...(showNamespace ? [NAMESPACE_COLUMN] : []),
      NAME_COLUMN,
      ...columnsForKind({ apiVersion, resource }, printerColumns).map((c) =>
        c.status && incidentsOf ? withIncidentMarker(c, incidentsOf) : c,
      ),
      AGE_COLUMN,
    ],
    [showNamespace, apiVersion, resource, printerColumns, incidentsOf],
  );
  // The user's order and choices, else each column's default.
  const { choices, changed, setShown, setOrder, reset } = useTableColumns({ apiVersion, resource });
  const allColumns = useMemo(() => arrange(defaultColumns, choices.order), [defaultColumns, choices.order]);
  const open = useCallback((o: ClusterCachedDataObject) => onOpen(o.uid), [onOpen]);
  // The actions stay out of the picker: always drawn, always last.
  const columns = useMemo(
    () => [
      ...allColumns.filter((c) => isShown(c, choices.shown)),
      actionsColumn(gvr, kind, onAction, disabledActions, open),
    ],
    [allColumns, choices.shown, gvr, kind, onAction, disabledActions, open],
  );
  const namespaceShown = showNamespace && isShown(NAMESPACE_COLUMN, choices.shown);

  // The text filter narrows the rows first; the tabs count and bucket what it leaves.
  const [query, setQuery] = useState('');
  // It matches the namespace only while the column shows it: under a scope every row
  // shares one, and matching it would keep them all.
  const matched = useMemo(
    () => objects.filter((o) => matchesFilter(o, query, { namespace: namespaceShown })),
    [objects, query, namespaceShown],
  );

  const verdictOf = verdictForKind(gvr);
  const [bucket, setBucket] = useState<Bucket>('all');
  // The tab, where the kind has tabs, and the filter ride a dashboard chat's send while
  // the table draws them: not in place of its rows, as the returns below the hooks do.
  const controlsDrawn = active && hasSnapshot(phase) && (objects.length > 0 || openUid !== undefined);
  useShowDashboardControls(controlsDrawn && verdictOf ? BUCKET_TAB[bucket] : null, controlsDrawn ? query : '');
  // Each row's verdict is read once, for both the counts and the tab's rows.
  const verdicts = useMemo(() => (verdictOf ? matched.map(verdictOf) : undefined), [matched, verdictOf]);
  const counts = useMemo(() => {
    const n: Record<Bucket, number> = { all: matched.length, ok: 0, failing: 0, pending: 0, paused: 0 };
    if (verdicts) for (const v of verdicts) n[v] += 1;
    return n;
  }, [matched, verdicts]);
  const inBucket = useMemo(
    () => (verdicts && bucket !== 'all' ? matched.filter((_, i) => verdicts[i] === bucket) : matched),
    [matched, verdicts, bucket],
  );

  // Unsorted is the watch's order: namespace, then name.
  const [sort, setSort] = useState<TableSort>();
  // A sort by a column the table no longer draws, such as Namespace once a namespace is
  // picked, reads as unsorted.
  const sortColumn = columns.find((c) => c.key === sort?.key);
  // A column sorted by the clock is sorted again each second, by a fresh copy of the same
  // sort: a running job overtakes a finished one with no new frame.
  const sortsByClock = Boolean(sortColumn?.sortsByClock);
  useEffect(() => {
    if (!sortsByClock) return undefined;
    const id = setInterval(() => setSort((s) => s && { ...s }), 1000);
    return () => clearInterval(id);
  }, [sortsByClock]);
  const rows = useMemo(
    () => (sort && sortColumn?.sortValue ? sortRows(inBucket, sortColumn.sortValue, sort.desc) : inBucket),
    [inBucket, sort, sortColumn],
  );
  // A press sorts by the column, the next reverses it, the next unsorts.
  const onSort = (key: string) => {
    const first = Boolean(columns.find((c) => c.key === key)?.descFirst);
    if (sort?.key !== key) setSort({ key, desc: first });
    else if (sort.desc === first) setSort({ key, desc: !first });
    else setSort(undefined);
  };

  // Closing the detail removes the control that had focus, so the search takes it.
  const searchRef = useRef<HTMLInputElement>(null);
  const focusSearch = useRef(false);
  const onClose = useCallback(() => {
    focusSearch.current = true;
    onOpen(undefined);
  }, [onOpen]);
  useEffect(() => {
    if (!focusSearch.current || openUid !== undefined) return;
    focusSearch.current = false;
    searchRef.current?.focus();
  });

  // No active cache streams nothing — say so rather than spin forever.
  if (!active) {
    return (
      <p className="text-sm text-muted-foreground">
        No synced cache for this cluster yet — {kind.toLowerCase()} objects appear once syncing has started.
      </p>
    );
  }

  // Held until the snapshot's Bookmark lands, so the empty state below can only be
  // reached once the kind is genuinely known to have no objects.
  switch (snapshotState(phase)) {
    case 'loading':
      return (
        <div className="flex items-center gap-2 text-sm text-muted-foreground">
          <Spinner size="sm" />
          Loading {kind.toLowerCase()}…
        </div>
      );
    case 'failed':
      return <p className="text-sm text-muted-foreground">The {kind.toLowerCase()} objects could not be loaded.</p>;
    case 'held':
      break;
  }

  // An open object stays on screen to say it is gone, even when it was the last.
  if (objects.length === 0 && openUid === undefined) {
    return (
      <p className="text-sm text-muted-foreground">
        No {kind.toLowerCase()} objects
        {namespace !== undefined && (
          <>
            {' in '}
            <VisibleText text={namespace} />
          </>
        )}
        .
      </p>
    );
  }

  const plural = label.toLowerCase();
  const tabs = verdictOf && (
    <Tabs value={bucket} onValueChange={(value) => setBucket(value as Bucket)}>
      <TabsList aria-label={`${label} by status`}>
        {BUCKETS.map((b) => (
          <TabsTrigger key={b} value={b} className="gap-1.5 px-2.5">
            {BUCKET_LABEL[b]}
            <span
              className={cn(
                'text-xs font-normal tabular-nums',
                // A count above zero takes its verdict's colour; All and a zero stay muted.
                b !== 'all' && counts[b] > 0 ? TONE[VERDICT_TONE[b]].text : 'text-muted-foreground',
              )}
            >
              {counts[b]}
            </span>
          </TabsTrigger>
        ))}
      </TabsList>
    </Tabs>
  );
  const search = (
    <SearchBox
      ref={searchRef}
      aria-label={`Filter ${plural}`}
      placeholder="Search"
      value={query}
      onChange={(e) => setQuery(e.target.value)}
      onKeyDown={(e) => {
        if (e.key === 'Escape') setQuery('');
      }}
    />
  );

  if (openUid !== undefined) {
    return (
      <div className="-mr-2.5 flex min-h-0 flex-1">
        <ListPane widthKey="dashboard-objects-list-width" resizeLabel={`Resize ${plural} list`}>
          {/* The tabs scroll sideways in a list narrower than they are. */}
          {tabs && <div className="shrink-0 overflow-x-auto">{tabs}</div>}
          {search}
          <ObjectsList
            rows={rows}
            inScope={objects.length}
            plural={plural}
            showNamespace={namespaceShown}
            verdictOf={verdictOf}
            openUid={openUid}
            onOpen={onOpen}
          />
        </ListPane>
        <ObjectDetail
          uid={openUid}
          className="ml-2 min-w-0 flex-1"
          gvr={gvr}
          kind={kind}
          namespaced={namespaced}
          object={objects.find((o) => o.uid === openUid)}
          settled={phase === 'live'}
          statusOf={statusForKind(gvr)}
          incidentsOf={incidentsOf}
          onAction={onAction}
          disabledActions={disabledActions}
          onClose={onClose}
        />
      </div>
    );
  }

  const sortedBy = sortColumn?.header ?? (namespaceShown ? 'Namespace' : 'Name');
  return (
    <>
      {tabs && <div className="mb-3">{tabs}</div>}
      {/* The table's own controls, on the row over it: the filter left, the picker right. */}
      <div className="mb-3 flex items-center gap-2">
        {search}
        <div className="ml-auto">
          <ColumnPicker
            columns={allColumns.map((c) => ({
              key: c.key,
              header: c.header,
              shown: isShown(c, choices.shown),
              hideable: c !== NAME_COLUMN,
            }))}
            onToggle={setShown}
            onReorder={setOrder}
            onReset={reset}
            changed={changed}
          />
        </div>
      </div>
      {/* A tab or a query that leaves no row draws the table empty, its footer counting zero. */}
      <div
        className={cn(
          'flex min-h-0 flex-1 flex-col overflow-hidden rounded-lg border bg-background shadow-sm',
          TABLE_CELLS,
        )}
      >
        <VirtualTable
          rows={rows}
          rowKey={rowKey}
          columns={columns}
          rowSize={TALL_ROW}
          headerClassName={TABLE_HEADER}
          sort={sortColumn && sort}
          onSort={onSort}
        />
        <div className="flex justify-between gap-4 border-t bg-muted px-4 py-2.5 text-xs text-muted-foreground">
          <span>
            Showing {rows.length} of {objects.length} {plural}
          </span>
          <span>
            Sorted by <VisibleText text={sortedBy.toLowerCase()} />
          </span>
        </div>
      </div>
    </>
  );
}
