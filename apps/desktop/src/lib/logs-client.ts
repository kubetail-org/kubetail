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

// The one place the app makes a log `Client`: `logsFetch` and `logsTail` over the app's urql
// client, for one view of one cluster. Cursors pass through as Local-Server wrote them. Operation
// errors reach the error bus through `errorReportExchange`; a page's also rejects its fetch, and
// a tail's calls `onFailed`, for the window to see.

import { createRequest } from 'urql';
import type { CombinedError, Client as UrqlClient } from 'urql';
import { pipe, subscribe } from 'wonka';

import { graphql } from '@/gql';
import type {
  LogsFetchInput,
  LogsFetchQuery as LogsFetchResult,
  LogsTailSubscription as LogsTailResult,
} from '@/gql/graphql';
import { refusalOf } from '@/lib/graphql/refusal';
import { instanceKey, previousNanosecond } from '@/lib/log-viewer';
import type { Client, Cursor, Exclusion, LogLine, Notice, Page, Stream } from '@/lib/log-viewer';
import { scopeInput } from '@/lib/logs-view';
import type { LogsViewAction } from '@/lib/logs-view';

// The viewer keeps its own request, so a page's echo of it is not selected.
const LogsFetchQuery = graphql(`
  query LogsFetch($id: ClusterID!, $request: LogsFetchInput!) {
    logsFetch(id: $id, request: $request) {
      records {
        timestamp
        message
        truncatedBytes
        cursor
        stream {
          namespace
          podName
          containerName
          previous
          instance
        }
        place {
          nodeName
          region
          zone
          os
          arch
        }
        gap {
          after
          before
        }
      }
      page {
        prev
        next
        follow
      }
      notices {
        code
        message
      }
      excluded {
        stream {
          namespace
          podName
          containerName
          previous
          instance
        }
        reason
        message
        token
      }
    }
  }
`);

const LogsTailDocument = graphql(`
  subscription LogsTail($id: ClusterID!, $request: LogsTailInput!) {
    logsTail(id: $id, request: $request) {
      type
      record {
        timestamp
        message
        truncatedBytes
        cursor
        stream {
          namespace
          podName
          containerName
          previous
          instance
        }
        place {
          nodeName
          region
          zone
          os
          arch
        }
        gap {
          after
          before
        }
      }
      notice {
        code
        message
        exclusion {
          stream {
            namespace
            podName
            containerName
            previous
            instance
          }
          reason
          message
          token
        }
      }
      ended {
        code
        message
      }
    }
  }
`);

// Field by field for the same reason: the library's types are the wire's without `__typename`.
type LogRecord = NonNullable<LogsTailResult['logsTail']['record']>;

function streamOf({ namespace, podName, containerName, previous, instance }: LogRecord['stream']): Stream {
  return { namespace, podName, containerName, previous, instance };
}

function lineOf({ timestamp, message, truncatedBytes, cursor, stream, place, gap }: LogRecord): LogLine {
  return {
    timestamp,
    message,
    truncatedBytes,
    cursor,
    stream: streamOf(stream),
    place: { nodeName: place.nodeName, region: place.region, zone: place.zone, os: place.os, arch: place.arch },
    gap: gap ? { after: gap.after, before: gap.before } : null,
  };
}

type LogsPage = LogsFetchResult['logsFetch'];

function exclusionOf({ stream, reason, message, token }: LogsPage['excluded'][number]): Exclusion {
  return { stream: streamOf(stream), reason, message, token };
}

function pageOf({ records, page, notices, excluded }: LogsPage): Page {
  return {
    lines: records.map(lineOf),
    edges: { prev: page.prev, next: page.next, follow: page.follow },
    anchor: null,
    notices: notices.map(({ code, message }) => ({ code, message })),
    excluded: excluded.map(exclusionOf),
  };
}

type TailNotice = NonNullable<LogsTailResult['logsTail']['notice']>;

// A tail's `stream-excluded` notice carries the exclusion: a tail answers no `excluded` list.
function tailNoticeOf({ code, message, exclusion }: TailNotice): Notice {
  return exclusion ? { code, message, exclusion: exclusionOf(exclusion) } : { code, message };
}

// Tells one tail's operation from the next. urql keys an operation on query + variables
// alone, so two tails from one cursor would share a stream and the first one's context:
// its resume point, and the only `onOpenFailed`.
let nextTail = 0;

export function createLogsClient(urql: UrqlClient, clusterId: string, action: LogsViewAction): Client {
  const scope = scopeInput(action);

  // A page's variables repeat — a landing read again, a `follow` polled again — and each must
  // reach Local-Server, never the cache's last answer.
  const read = async (request: LogsFetchInput): Promise<Page> => {
    const { data, error } = await urql
      .query(LogsFetchQuery, { id: clusterId, request }, { requestPolicy: 'network-only' })
      .toPromise();
    if (!data) throw new Error(refusalOf(error) ?? 'the logs request returned no page');
    return pageOf(data.logsFetch);
  };

  return {
    fetch: async (query) => {
      const { limit: pageSize } = query;
      const { excluded } = query;
      if (query.kind === 'Continue') return read({ cursor: query.cursor, seen: query.seen, pageSize, excluded });
      if (query.kind === 'Until')
        return read({ scope, until: query.at, seen: query.seen, pageFrom: 'Last', pageSize, excluded });
      if (query.kind === 'Since')
        return read({ scope, since: query.at, seen: query.seen, pageFrom: 'First', pageSize, excluded });
      if (query.kind !== 'At') return read({ scope, pageFrom: query.kind, pageSize, excluded });
      // Two disjoint halves: the older ends the nanosecond before the moment, so every line at
      // it is the newer's, and a limit cutting each at its own end leaves no hole between.
      const [older, newer] = await Promise.all([
        read({ scope, until: previousNanosecond(query.at), pageFrom: 'Last', pageSize, excluded }),
        read({ scope, since: query.at, pageFrom: 'First', pageSize, excluded }),
      ]);
      return {
        lines: [...older.lines, ...newer.lines],
        edges: { prev: older.edges.prev, next: newer.edges.next, follow: newer.edges.follow },
        anchor: older.lines.length,
        notices: [...older.notices, ...newer.notices],
        excluded: [...older.excluded, ...newer.excluded],
      };
    },

    tail: (cursor, seen, excluded, onFrame, onFailed) => {
      // A reconnect goes on from the same cursor, past the newest line it handed on of each
      // instance (G43). The given `seen` is opaque, so it goes too: Local-Server keeps the newer
      // of two lines of one instance. The view's exclusions as they stand go with those this tail
      // made, which the view may not have taken yet, and a tail opened without them would read
      // again (G32).
      const newest = new Map<string, Cursor>();
      const made: string[] = [];
      const request = () => ({
        cursor,
        seen: [...seen, ...newest.values()],
        excluded: [...new Set([...excluded(), ...made])],
      });
      let ended = false;
      // A tail that never opened is handed here rather than retried: its cursor would fail
      // the same way, so the window stops following. A tail that dies once open is
      // the exchange's to reconnect.
      const onOpenFailed = (error: CombinedError) => {
        ended = true;
        subscription.unsubscribe();
        // The exchange hands on at least one error.
        onFailed(new Error(error.graphQLErrors[0].message));
      };
      const shared = createRequest(LogsTailDocument, { id: clusterId, request: request() });
      nextTail += 1;
      const subscription = pipe(
        urql.executeSubscription(
          { ...shared, key: shared.key + nextTail },
          { reconnectVariables: () => ({ id: clusterId, request: request() }), onOpenFailed },
        ),
        subscribe(({ data }) => {
          if (ended) return;
          const frame = data?.logsTail;
          if (!frame) return;
          if (frame.type === 'Line') {
            if (frame.record) {
              const line = lineOf(frame.record);
              newest.set(instanceKey(line.stream), line.cursor);
              onFrame({ kind: 'Line', line });
            }
          } else if (frame.type === 'Notice') {
            if (frame.notice) {
              const notice = tailNoticeOf(frame.notice);
              if (notice.exclusion) made.push(notice.exclusion.token);
              onFrame({ kind: 'Notice', notice });
            }
          } else {
            // Tailing again would end the same way, so the reconnect the server's
            // `complete` brings must not happen.
            ended = true;
            onFrame({ kind: 'Ended', code: frame.ended?.code ?? '', reason: frame.ended?.message ?? '' });
            subscription.unsubscribe();
          }
        }),
      );
      return () => {
        ended = true;
        subscription.unsubscribe();
      };
    },
  };
}
