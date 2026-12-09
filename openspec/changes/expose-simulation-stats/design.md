## Context

`GET /v1/stats` (`internal/stats`, `Service.Build`) builds one `Document` per range from Mimir: totals, top lists, the series, the unique-source count from PostgreSQL, the traffic figures and the peak bit rate. Facts checked in the repository on `main` (2026-12-09):

- `BuildQueries` builds the PromQL of the totals and series with the literal range name (`24h`, `7d`, `30d`) and step name (`1h`, `6h`, `1d`). The job label is `STRIX_JOB`.
- `Service.series` evaluates range queries from `start+step` to `end+step` and labels each value with the start of its bucket `[t, t+step)`. The last point is the bucket in progress.
- `Service.Build` fails when any Mimir query of the totals, top lists or series fails; the handler then serves the last good document of that range, or 503 with `{"error": "statistics are temporarily unavailable"}`.
- The peak bit rate is the exception: `Service.peak` turns a Mimir failure or an empty result into `null`, and the document is still served (track-rate-limit-and-traffic, decision 10).
- `toCount` rounds to the nearest integer and maps NaN, zero and negative values to 0.
- The statistics cache is five minutes per range (`statsTTL`).

Lanius (change `measure-simulation`) adds the gauge `lanius_simulated_players` and the counter `lanius_simulation_interactions_total{kind}`. Neither exists in Mimir yet, so no query in this design has been run against a live backend.

## Decision drivers

- Players are a per-process population: a visitor sees one pod, and the numbers of the pods must not add up to a population that nobody sees.
- Simulation off must read as "no data", not as "zero players", and the website must hide the tile.
- Failure of Mimir must not look like the simulation being off.
- The response contract is additive: launchpad rejects unknown fields and deploys first.
- No name, text or session identifier leaves Mimir; the counters carry only `kind`.
- The query cost must fit the existing five-minute cache and the Mimir limits for a 30-day range.

## Considered options

### 1. Aggregation of the gauge over pods

1. **Sum over pods.** Rejected. Two pods with 50 fake players each are not a server with 100 players; the figure would double with every replica.
2. **Maximum over pods.** Chosen. The largest single population is the one a visitor could have seen.
3. **One value per pod.** Rejected. The contract is one integer; per-pod numbers leak pod topology and do not fit the tile.

### 2. Aggregation of the counters over pods

1. **Maximum over pods.** Rejected. Each pod counts its own events; the maximum undercounts.
2. **Sum over pods of `increase`.** Chosen. Every event is counted on exactly one pod, so the sum is the event count of the range. Pod restarts are handled by `increase`, as for the existing counters.

### 3. Null semantics

1. **`simulation` is `null` when the range has no gauge sample.** Chosen. Simulation off means that the instrument is not registered, so Mimir holds no sample for the range.
2. **`simulation` is an object with zeros when off.** Rejected. Zero players would be shown as "a quiet honeypot", which is a claim about traffic that nobody measured.
3. **`playersNow` from the range.** Rejected. The current value must be the newest sample; a value of an hour ago is not "now". `playersNow` is `null` when the newest sample of the last five minutes is missing, even though `simulation` is an object because the range has data.

### 4. Failure of a simulation query

1. **Silent `null`, as the peak does.** Rejected. A Mimir outage would hide the tile as "simulation off", which is false, and the caller could not tell the two cases apart.
2. **The document fails, as the totals and the series do.** Chosen. The contract asks for the same error behaviour as the rest of `/v1/stats`: the last good document is served, or 503. The cost is that a failure of the simulation queries also hides the other figures of that range for that build; the four extra queries are the same backend, so they fail together in practice.

### 5. Curve steps without a sample

1. **`0`.** Rejected. A pod that was down or a step without the simulation is not "zero players".
2. **`null`.** Chosen. It is the same rule as `peakBitsPerSecond`: "not measured" is not shown as a value. The contract says "integer"; this deviation is listed in the open questions and must be accepted by launchpad before the code pull request.

### 6. Query shape for the gauge

1. **Subquery `max_over_time(sum(...)[range:5m])`, as the peak does.** Rejected for the gauge. The gauge is already a per-pod value; a subquery multiplies the evaluation work and adds nothing.
2. **`max(max_over_time(lanius_simulated_players{job}[window]))`.** Chosen for the peak and for each curve step (window `24h`, `7d`, `30d` for the peak; the step name for the curve).
3. **`max(last_over_time(lanius_simulated_players{job}[5m]))`** for `playersNow`. Chosen over the instant default lookback, so that the five minutes are written in the query and do not depend on the Mimir lookback setting.

### 7. Shape of `points` and `interactions`

- `points` has the same timestamps and count as `series.points`, so that a client can draw both on one axis; `t` is the start of the bucket in UTC, RFC 3339.
- `interactions` always carries the six keys `mention`, `whisper`, `reply`, `plugins`, `version`, `op_command` in this fixed order, using the existing `Entry` type. A key without an increase is `0`.

## Decision

Options 1.2, 2.2, 3.1, 4.2, 5.2, 6.2 and 6.3, and 7 as written above.

Shape of the document:

```go
// Simulation describes the simulated Paper server of the honeypot. It is nil when Mimir has
// no simulation sample in the range.
type Simulation struct {
	PlayersNow   *int64        `json:"playersNow"`
	PlayersPeak  int64         `json:"playersPeak"`
	Points       []SimPoint    `json:"points"`
	Interactions []Entry       `json:"interactions"`
}

type SimPoint struct {
	T       string `json:"t"`
	Players *int64 `json:"players"`
}
```

`Document` gains `Simulation *Simulation` with the JSON key `simulation`, placed after `trafficBasis`. `Build` calls the simulation queries after the series and before the traffic figures. `withEmptyLists` is extended so that `points` and `interactions` are `[]` and never `null` when the object is present.

Queries are built in `BuildQueries` next to the existing ones, with the job name of the configuration:

## Backend queries

| Figure | PromQL | Evaluation | Verified against a live backend |
|---|---|---|---|
| `simulation` presence and `playersPeak` | `max(max_over_time(lanius_simulated_players{job="%s"}[%s]))` with the range name | instant at `now` | No. The metric exists only after `measure-simulation` is deployed. Live check: task 0.3. |
| `playersNow` | `max(last_over_time(lanius_simulated_players{job="%s"}[5m]))` | instant at `now` | No. Same as above. |
| `points[].players` | `max(max_over_time(lanius_simulated_players{job="%s"}[%s]))` with the step name | range from `start+step` to `end+step`, step of the range; the value of `t` is the bucket start | No. |
| `interactions[].count` | `sum by (kind) (increase(lanius_simulation_interactions_total{job="%s"}[%s]))` with the range name | instant at `now`; `kind` maps to the key, samples without `kind` are left out | No. |

Notes on the queries:

- The series query uses the same offset as the existing series (value at `t+step` belongs to `t`), so the simulation curve and `series.points` line up.
- `max_over_time` over `30d` on a raw gauge is the most expensive query of the document. It runs once per five minutes at most. Its cost is to be measured on Mimir before the code pull request is merged (task 0.4).
- All values pass through `toCount`, except the curve, where `NaN` or a missing sample gives `null`.

## Consequences

- The website receives `simulation` as an additive field. It must accept it before Strix sends it; otherwise it rejects the whole document (deploy order: launchpad, then Strix).
- The current number is at most five minutes old by its definition and up to five minutes older again because of the statistics cache. The website must label it "as of" with `generatedAt` and must not call it live.
- Four or more extra Mimir queries per statistics build; one build per range per five minutes.
- A failure of the simulation queries takes the whole statistics document of that build down (decision 4.2). The stale-document rule keeps the website up.
- Null in the curve means "not measured" and must be drawn as a gap, not as a zero.

## Open questions

1. **`null` in the curve (decision 5.2) against the contract's "integer".** Recommended: `null`. The maintainer confirms it before the code pull request, and launchpad is told.
2. **Failure behaviour (decision 4.2) against the peak's `null`.** Recommended: the document fails, as in the contract. Confirm that a Mimir outage should hide the other figures of the range rather than the simulation alone.
3. **Cost of the 30-day peak on raw samples.** Run the peak query for `30d` on the live Mimir and record the duration; if it is too slow, use a recording rule in the Mimir namespace (a Kubernetes-FLUX change) and keep the query name.
4. **Interactions summed over pods.** The contract says "max across pods, never sum" for the players. This design applies the sum to the counters only, because each event happens on one pod. Confirm with the maintainer.
5. **Staleness of `playersNow`.** The website shows the figure as of `generatedAt`. Confirm that a figure up to ten minutes old (five-minute window plus cache) is acceptable on the page.
