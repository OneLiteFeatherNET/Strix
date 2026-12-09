## Why

The honeypot Lanius pretends to be a busy Paper server: it generates fake players so that bots behave as they would on a real server. The threat-landscape page of the website explains the honeypot, but it cannot show what the simulation does. Visitors cannot see how many fake players are online, how that number moves over the day, or whether bots ever talk to the fake players. Lanius will count these facts in Mimir (change `measure-simulation` in Lanius). Strix is the public read path for Mimir, so the numbers must reach the website through `GET /v1/stats`.

BLUF: this change adds one field, `simulation`, to `GET /v1/stats`. It carries the number of fake players online now, the peak and the curve over the requested range, and the six interaction counts (mentions, whispers, replies, plugin and version probes, operator-command attempts). All figures come from Mimir and no fake player name or text leaves Mimir. The field is `null` when Mimir has no simulation data in the range, so a honeypot with the simulation switched off shows nothing. Launchpad must accept the field before Strix sends it.

**Commit type and scope:** `feat(api)`. The code pull request is titled `feat(api): expose the simulated server in the stats`.

## What Changes

- **New field `simulation` in `GET /v1/stats`** (object or `null`), camelCase like the other fields. Its keys are `playersNow`, `playersPeak`, `points` and `interactions`. The exact contract is in `specs/honeypot-stats-api/spec.md`.
- **Gauge figures use the maximum over pods.** Each pod runs its own fake population and a visitor reaches one pod, so the players of one pod are the honest figure. The figures are never summed over pods.
- **Interaction figures are summed over pods.** They count visitor events, and each event happens on exactly one pod, so the increase is added up across pods.
- **Null semantics.** `simulation` is `null` when the range has no sample of `lanius_simulated_players`. `playersNow` is `null` when the newest sample is older than five minutes. A step of the curve without any sample is `null`, not `0`.
- **Failure behaviour.** A failed Mimir query for the simulation fails the statistics document as the other Mimir figures do: the last good document is served, or 503 with the usual error body. It does not silently show the simulation as off.
- **Same cache and range handling.** The document is cached for five minutes per range, as today. The range parameter, the step of each range and the `Cache-Control` header do not change.
- **No schema change, no new dependency, no new configuration.** Strix reads Mimir only; the job label is the configured `STRIX_JOB`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `honeypot-stats-api`: the statistics document gains the `simulation` field. The delta uses `ADDED` requirements under that name, as `add-bot-groups` and `track-rate-limit-and-traffic` do; the capability is not archived yet and its requirements are not yet in `openspec/specs/`.

## Dependencies

- **Lanius, change `measure-simulation` (`feat(honeypot)`):** the gauge `lanius_simulated_players{job="lanius"}` and the counter `lanius_simulation_interactions_total{job="lanius",kind=...}`. Until Lanius ships them, the field is `null` on every range, which is the correct answer for a honeypot without the simulation.
- **Launchpad, change `show-simulated-server` (`feat(threats)`):** reads the field and shows the tile. Launchpad rejects unknown fields, so **launchpad is deployed first**; only then may Strix send `simulation`.
- **Kubernetes-FLUX:** none. `/v1/stats` is already routed, and Strix contacts no new host.

## Out of scope

- Any fake player name, username, chat text, address or session identifier. The website shows counts only; the contract of the stats forbids these values, and the simulation counters carry no attributes beyond `kind`.
- A per-pod breakdown, a per-kind time series or a top list of interactions. The six counts are totals of the range.
- Storing simulation figures in PostgreSQL or back-filling them from before the deployment of Lanius. Retention is Mimir's.
- The tile, its texts and the FAQ entry on the website (Launchpad, `show-simulated-server`).
- The Lanius metrics and the amendment of the `simulate-paper-server` decision (Lanius, `measure-simulation`).
- Authentication of the public endpoint, and any change to the other fields of `GET /v1/stats`.
