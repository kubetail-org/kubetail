# Log stream health

**Not part of this work.** It is the first of [the next steps](next-steps.md), kept here whole
so the issue and the spec that follow can start from what was decided.

It was designed alongside [the logging refactor](README.md), folded into its steps, and then
taken out again to keep that work to the core. [Where it fits](#9-where-it-fits) names the
steps it touched, by their numbers in that spec.

## The goal

**In the app:** the log viewer's toolbar says how many of the view's containers are being read,
how many are being tried again, and how many were excluded. Clicking it lists each one, with the
reason and a Reload button.

Every container instance in a view has a **health**: whether its log can be read. `Fetch` and
`TailFromCursor` both report it.

Three things stay apart:

- **Health is state**: whether an instance can be read now.
- **A notice is an event**: something that limited the lines a response returned.
- **A hole is data**: lines missing before a record (`LogRecord.gap`).

An instance can be healthy and still have a hole in its history.

## Design

### 1. A verdict, a reason and a failure

Health has three parts, shaped as `ClusterCacheHealth` is: a coarse verdict, what lies behind
it, and why.

| Part | Answers | Values |
| --- | --- | --- |
| `status` | Can the user trust they are seeing this stream? | `Unknown`, `Healthy`, `Degraded` |
| `reason` | What is the engine doing with it? | `NotRead`, `Reading`, `Retrying`, `Excluded` |
| `failure` | Why, when something went wrong | A kebab-case code: `read-failed`, `denied`. Empty otherwise |

Each reason has one verdict:

| `reason` | `status` | Meaning |
| --- | --- | --- |
| `NotRead` | `Unknown` | Nothing has asked the cluster for this instance's log yet |
| `Reading` | `Healthy` | The last read of it answered |
| `Retrying` | `Degraded` | A read of it failed, and it is being tried again |
| `Excluded` | `Degraded` | The view has stopped reading it, for the rest of the browsing session |

- **The verdict is for a roll-up and a colour.** A fleet of 100 streams folds to the worst one.
- **The reason is what code acts on.** It is a closed set, listed in
  `graph/log-stream-health-reasons.json` beside the schema, as
  `cluster-cache-health-reasons.json` lists the cache's. A test fails when the engine can give a
  reason the file lacks.
- **The reasons use the spec's own words**: the engine *tries again*
  ([step 8](8-failures.md#2-the-tries)), and an instance is *excluded*
  ([step 8](8-failures.md#3-an-exclusion)).

**Transitions**

| From | To | When |
| --- | --- | --- |
| `NotRead` | `Reading` | A read of the instance answers |
| `NotRead`, `Reading` | `Retrying` | A tail's follow of it fails |
| `Retrying` | `Reading` | A try works ([step 16](16-the-outage.md#1-an-outage)) |
| `Retrying` | `Excluded` | The tries are spent |
| `NotRead`, `Reading` | `Excluded` | An answer that ends it at once: a 403, an unknown status |

- **`Excluded` is final within a browsing session.** What starts a new session is
  [step 8's table](8-failures.md#4-exclusions-are-the-views-state).
- **`Reading` and `Retrying` can alternate any number of times.**
- **A quiet instance is `Reading`** while its connection is up.
- **Health is about the log, not the container.** A container that crashed has a log that reads
  well. The viewer never shows this as the pod's status.

### 2. What a page reports, and what a tail reports

A page and a tail apply different rules to the same reasons.

| `reason` | A page | A tail |
| --- | --- | --- |
| `NotRead` | The page answered the instance from the file alone | Its follow has not connected yet |
| `Reading` | The page read it from the cluster, on any try | Its follow is connected |
| `Retrying` | Never. A page's tries end inside the request | Its follow is in an outage |
| `Excluded` | The tries were spent, or it came excluded | The outage passed its limit, or it came excluded |

- **A page's health is taken when its reads are done.** A 503 that a second try got
  past leaves the instance `Reading`.
- **Reading from the file proves nothing about the cluster.** An instance a page did not need to
  ask about stays `NotRead`.
- **Health belongs to the browsing session.** Two views that share a syncer can report different
  health for one instance: one excluded it an hour ago, the other opened just now.

### 3. Who decides

| Layer | What it does |
| --- | --- |
| Syncer | Reports facts: a demand's outcome, and whether a follow is connected and since when |
| Page, tail | Turns the facts into a reason, by its own tries and limits |
| GraphQL | Carries the health |
| Viewer | Keeps the session's health, shows it, and sends the exclusions back |
| Agent tools | Tell the model which instances were not `Healthy`, so it knows what it did not see |

The syncer holds no health. It cannot: health depends on the view.

### 4. In Go

In `logs/api.go`, beside the other types callers name:

```go
// StreamHealth is whether a view can read one container instance.
type StreamHealth struct {
	Stream    refusal.Stream
	Instance  string       // opaque; the same on every record of the instance
	Reason    HealthReason // NotRead, Reading, Retrying or Excluded
	Failure   refusal.Code // why it is Retrying or Excluded; "" otherwise
	Message   string
	Since     time.Time    // when the problem began; zero when unknown or none
	Exclusion string       // set when Excluded; a caller sends it back in Excluded
}

// Status is the verdict Reason folds to.
func (h StreamHealth) Status() HealthStatus
```

- **The verdict is derived, never stored.** One function maps a reason to its status, so the two
  cannot disagree.
- `FetchResponse.Streams []StreamHealth` lists every instance the page resolved.
- `TailFrame` gains one field, `Streams`. A frame still has exactly one field set.
- `FetchRequest.Excluded` and `TailRequest.Excluded` stay, as lists of the `Exclusion` strings.
- An exclusion string decodes to the unexported `exclusion` of
  [step 8](8-failures.md#3-an-exclusion).

### 5. In GraphQL

The schema's own conventions apply:

- **The shape is `ClusterCacheHealth`'s**: `status`, `reason`, `failure`, `message`.
- **`reason` is a `String` from a closed CamelCase set**, as a condition's is. A client treats
  one it does not know as `Degraded`.
- **`failure` is a code from the kebab-case set a `LogNotice` and a refusal share.**
- **An opaque value is a `String`**, as a record's `cursor` is. Not `ID`.
- **A string that may have nothing to say is non-null and empty**, as `Condition.message` is.
- **Every field is described**, and cluster text is marked as text to draw.
- **A tail frame is detected by `type`**, never by which field is set.

```graphql
"A log stream's verdict: whether the view can be trusted to show it. It says nothing of the container's own state."
enum LogStreamHealthStatus {
  "Nothing has asked the cluster for this instance's log yet."
  Unknown
  "The last read of it answered."
  Healthy
  "It is being tried again, or the view has stopped reading it. `reason` says which."
  Degraded
}

"""
One container instance's health in a view. Shaped like `ClusterCacheHealth`: a verdict, what
lies behind it, and why. Every string but `reason` and `exclusion` is cluster text: draw it as
text.
"""
type LogStreamHealth {
  "The instance. Its `instance` is the key."
  stream: LogStream!
  status: LogStreamHealthStatus!
  """
  What the engine is doing with the stream: `NotRead`, `Reading`, `Retrying` or `Excluded`.
  `Retrying` comes from a tail alone. `Excluded` lasts until the view is read again from a new
  start. Every reason this can carry is in `log-stream-health-reasons.json`, beside this schema.
  """
  reason: String!
  "Why it is `Retrying` or `Excluded`: one of the kebab-case codes a `LogNotice` carries. Empty otherwise."
  failure: String!
  "The failure in the user's words. Empty when there is nothing to explain."
  message: String!
  "When the problem began. Null when there is none, or when it is not known."
  since: Time
  "Set when `Excluded`. Opaque: pass it back in `excluded` on every later read of the view."
  exclusion: String
}
```

`LogStream` carries the instance, which the core adds, so a record and a health entry join on
one key:

```graphql
type LogStream {
  # the existing fields
  "Names this instance of the container. Opaque. A restart gives another."
  instance: String!
}
```

**A page**

```graphql
type LogsFetchResult {
  # the existing fields
  "Every instance the page resolved, sorted by namespace, pod, container and instance, with its health. Never null."
  streams: [LogStreamHealth!]!
}
```

It lists every instance, the ones that gave no line and the excluded ones included. At most 100
containers are in scope, each with a previous and a current instance, so at most 200 entries.

**A tail**

```graphql
type LogsTailFrame {
  # the existing fields
  "Every instance in the view, with its health. Set on `Streams`. Replace what you hold."
  streams: [LogStreamHealth!]
}

enum LogsTailFrameType {
  Line
  Notice
  Streams
  Ended
}
```

**`Streams` is the one health frame. It is always the whole set.**

It is sent:

1. once, first, when the tail opens;
2. when an instance's reason changes: it starts failing, recovers or is excluded;
3. when the set of instances changes: a pod joins, leaves or restarts.

- **A line never causes one.** A healthy tail that runs for an hour sends the first and no
  more.
- **A health change does not wait for a line.** A silent container's health can change.
- **An instance not in the frame has left the view.**
- **Changes that land together go out as one frame.** A rollout that moves ten pods in a second
  sends one, after the burst settles ([step 14](14-the-view-moves.md#2-reconcile)).
- **The subscriber replaces its map**, and patches nothing. A frame that was missed or folded
  wrong is put right by the next one.

Example:

```
Streams   web-1 Healthy Reading, web-2 Healthy Reading
Line      web-1
Line      web-2
Line      web-1
Streams   web-1 Healthy Reading, web-2 Degraded Retrying read-failed
Line      web-1
Streams   web-1 Healthy Reading, web-2 Healthy Reading
Line      web-2
Streams   web-1 Healthy Reading, web-2 Degraded Retrying read-failed
Streams   web-1 Healthy Reading, web-2 Degraded Excluded read-failed
Line      web-1
```

At most 200 entries are in a frame. Health changes are rare next to lines, so the size costs
little.

**What this does to the read contracts**

Health adds no read. It rides in the Fetch's result and in the tail's frames.

By [the taxonomy](../../../apps/desktop/docs/read-contracts/README.md#the-taxonomy), a set of
streams with their health is a collection, and its subscription would be a collection watch. It
cannot be one. Health belongs to one browsing session, and the service keeps no session: a read
of its own would have nothing to tell it which exclusions apply. Two windows on one Deployment
can rightly disagree about one container.

Riding in the tail also fixes the order: an instance's last lines, then the frame that says it
is excluded, then no more of its lines. Two connections could promise no such order.

So the cursor tail's contract is amended. Today it says a tail's subscriber "holds no state the
publisher gave it". With health:

- **A cursor tail may carry one state frame beside its entries**: the whole of a value, as a
  state watch delivers it. The subscriber replaces what it holds.
- **It is the tail's first delivery**, before any entry. A resume after a drop sends it again.
- **Entries keep their contract.** The subscriber still appends them and keeps their cursors.
- **`Ended` is still the last frame.**

The landing changes three documents for this
([the README](README.md#when-it-lands)): the cursor tail's section of the read contracts, the
webview guide's line that a tail has no reducer, and a new ADR.

**The requests** carry the exclusions back:

```graphql
input LogsFetchInput {
  # the existing fields
  "Each an `exclusion` a `LogStreamHealth` carried. Those instances are not read."
  excluded: [String!]
}
```

`LogsTailInput` gains the same field.

### 6. Health and exclusions are one thing

An exclusion is not reported in a list of its own. It is a health entry.

- **An `Excluded` entry carries its exclusion string and its failure.**
- **The viewer collects the strings** and sends them with every later read, by the lifecycle of
  [step 8](8-failures.md#4-exclusions-are-the-views-state).
- **A page cursor still carries its page's exclusions**, for a caller with no session: the
  agent's tools.
- **An exclusion string the service did not write is `cursor-invalid`.**

### 7. What is health, and what is a notice

| What happened | How it is reported |
| --- | --- |
| A stream is being tried again | Health: `Degraded`, `Retrying` |
| It recovered | Health: `Healthy`, `Reading` |
| It was excluded | Health: `Degraded`, `Excluded`, with its exclusion string |
| A loud second, or a missing previous log | A `stream-skipped` notice |
| A clock went backward | A `clock-regressed` notice |
| Lines are missing before a record | A hole on the record (`LogRecord.gap`) |

No notice says a stream is retrying, recovered or excluded.

`too-loud` is not a notice of its own. It is the reason a `stream-skipped` notice gives.

### 8. The viewer

- **One map per browsing session**, from `stream.instance` to its health.
- **`Excluded` sticks.** Two reads can be in flight at once, and an older answer can arrive
  last. A page or a frame that says `Reading` never overwrites `Excluded`. Only a new session clears
  it.
- **A `Streams` frame replaces the map**, apart from the entries that are `Excluded`. It is
  folded with `stateWatchReducer`'s rule: replace, never merge.
- **The toolbar's mark is the worst verdict in the view**, drawn with the status marks the app
  already uses for cache health. No emoji.
- **Beside it, the counts are by reason**: how many are retrying and how many are excluded. One
  number for `Degraded` would hide the difference the user acts on: a retrying stream needs
  nothing, an excluded one needs a reload.
- **Clicking it lists each instance that is not `Healthy`**: the container, the reason, the
  message, how long, and Reload.
`LogsRead` and `LogsWatch` give the model the instances that are not `Healthy`, with their
reasons and failures, through `logline.ForModel`.

### 9. Where it fits

| Step | What it builds |
| --- | --- |
| 1, [the contract](../../../local-server/internal/services/logs/README.md) | The verdicts, the reasons, the transitions, and what a page and a tail each report, as numbered guarantees |
| [2, the skeleton](2-skeleton.md) | `StreamHealth`, `HealthReason` and `HealthStatus` in `api.go`. `LogStream.instance` |
| [3, the test ground](3-test-ground.md) | The model holds each instance's health. The seeded tests check that `Excluded` is never left |
| [8, failures](8-failures.md) | A page's `streams`, the wire types, the reasons file, the viewer's map and toolbar |
| [12, Follow](12-follow.md) | `Following` reports connected or not, and since when |
| [13, the tail](13-tail.md) | The first `Streams` frame |
| [14, the view moves](14-the-view-moves.md) | A `Streams` frame when an instance joins or leaves, one for a burst |
| [16, the outage](16-the-outage.md) | A `Streams` frame when an instance goes to `Retrying`, back to `Reading`, or to `Excluded` |

After a schema change: `make generate-desktop`, then `make vet-desktop test-desktop`.

## Acceptance cases

**The viewer**

1. A page comes back with `web-2` `Excluded`. The toolbar's mark is degraded, its counts say one
   excluded, and the list names `web-2`, its message and Reload.
2. An older page then arrives that says `web-2` is `Reading`. The toolbar still shows it
   excluded.
3. A tail sends a `Streams` frame with `web-2` `Retrying`, then one with it `Reading`. The retrying
   count moves and moves back.
4. A `Streams` frame without `web-3` removes `web-3` from the map.
5. A reason the viewer does not know is drawn as degraded.

**Pure logic**

6. Each reason folds to the verdict of section 1's table.
7. Every reason the engine can give is in `log-stream-health-reasons.json`, and the file names no
   other.

**The page**

8. A page read wholly from the file reports every instance `Unknown`, `NotRead`.
9. `web-1` answers 503 once, then 200. The page reports it `Healthy`, `Reading`.
10. `web-1` answers 503 on every try. The page reports it `Degraded`, `Excluded`, with the
    failure `read-failed`, an exclusion string and a `since`.
11. No page reports `Retrying`.
12. `streams` lists an instance that gave the page no line.
13. A container with a previous and a current instance has two entries, with different `instance`s.

**The tail**

14. The first frame of every tail is `Streams`.
15. A silent container's follow fails. A `Streams` frame says it is `Retrying`, with no line sent.
16. A tail that sends 10,000 lines with no health change sends one `Streams` frame.
17. Two instances change in one moment. One `Streams` frame carries both.
18. A pod joins the view. A `Streams` frame lists it.
19. `web-2` is excluded. Its frame carries the exclusion string, and a page sent with that
    string reads no line of `web-2`.
20. A tail opened with `web-2` excluded lists it as `Excluded` in its first frame.

**The tools**

21. `LogsRead`'s result names each instance that is not `Healthy`, with its reason and failure.
