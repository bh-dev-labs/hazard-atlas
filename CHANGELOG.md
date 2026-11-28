# Changelog

## Unreleased

- Data sources re-verified against the live services on 2026-11-28 UTC, with four corrections:
  - **CWFIS active fires** now requests only the record current at retrieval for each fire. The layer is a versioned history (about 190,000 rows) and GeoServer returns at most 10,000 in no useful order, so the unfiltered request showed 2,943 "active" fires, most of them superseded rows from fires that ended months earlier, where the filtered request returns 73. A response that is one page of a larger result is now marked partial instead of complete.
  - **CWFIS hotspots** are limited to the Canadian coverage box the snapshot states. The daily Fire M3 file spans North America; 300 of 457 rows in the sampled file lay outside the box and were shown anyway.
  - **Hazards (EONET)** now requests open and closed events and names its categories. Providers close floods and storms within days, so `status=open` returned 11 events for a window that holds 49.
  - **Hazards (GDACS)** now names every alert level and the four relevant event types. The default search omits Green alerts, so no GDACS-linked flood ever received a severity (0 of 30 matched; 29 of 30 with the levels named).
- GDACS severity no longer blocks the Hazards tab. Response times of 3.5 s to over 120 s were measured for one request, so the server waits 8 s, returns the events as partial, finishes the fetch in the background for up to two minutes, and the page asks again every 20 s until the assessments arrive. A snapshot saved without its overlay is retried after 2 minutes instead of 15, and the partial-state explanation is now shown in the interface.
- Fixed: a closed hazard whose last geometry carried a time of day (every cyclone track) produced an unparseable end date, which removed it from the timeline and broke the timeline bounds for the whole snapshot.

- Dependencies: Preact 11.0.2 (from 10.29), Vite 8.3.5, Playwright 1.64.1, axe-core 4.14, TypeScript tooling and `@types/node` to current; Go `modernc.org/sqlite` 1.61.0 and its transitive modules.
- Security hardening: every `/api/` request must now be same-origin (same-site pages on other local ports are refused, not just cross-site); EONET source links are rendered only when https; `/api/hazards?days=` is limited to 1–365; EONET `start`/`end` must be valid dates spanning at most one year; directory listings under `/assets/` and `/data/` return 404; `/api/ready` uses `PRAGMA quick_check` instead of a full integrity check; the release script no longer places Go build caches in world-writable `/tmp`.
- Performance: the font-parsing library loads only when country labels are turned on, cutting the initial script from 410 KB to 178 KB; the globe's base map is no longer repainted when only markers change; the time-zone picker, analysis charts and wildfire replay no longer redo expensive work on every frame; the wildfire panels are memoised so auto-rotate does not re-render the whole module; `/api/config` and the initial dataset are fetched once instead of three and two times, and hidden modules defer their first load.
- Server: a USGS `304 Not Modified` now updates the fetched time rather than re-saving the whole feed; CWFIS hotspots have their own rate-limit lane instead of sharing FIRMS's; demo fixtures are parsed and saved once per process; static assets carry `Cache-Control` headers; snapshot hashing and `/api/detail` avoid redundant copies and re-encoding.
- Shared `fmt`, `utc` and `safeURL` helpers live in `model.ts` instead of four copies; the clear-selection button's accessible name now matches its visible text (axe 4.14).

- Retained Copyright © 2026 Bruce Hoppe in source comments and LICENSE; removed the visible notice from the footer, Sources and About panels.

## 0.4.2 (2026-09-07 UTC)

- The footer credit is now the copyright notice “© 2026 Bruce Hoppe”.
- Removed every link to the project's own repository: from the footer, the earthquake About panel, the hazard Sources panel, the README and the quick start. Both panels now name the MIT licence, which ships with the application, in place of the former source-code link. Third-party credits that point at other projects, such as the tectonic plate dataset and the Tabler icon set, are unchanged, since those attributions are owed to their authors.
- `LICENSE` uses the © character instead of the ASCII `(c)` substitute. Third-party notices are reproduced verbatim and were not touched.

## 0.4.1 (2026-09-07 UTC)

- The footer credit is now the plain text “Built by Bruce Hoppe” rather than a link to the repository. The source code, licence and issue tracker remain linked from the About and Sources panels.

## 0.4.0 (2026-09-07 UTC)

- New **Hazards** tab covering every NASA EONET category except wildfires and earthquakes, which keep their existing pipelines: EONET's own earthquakes category is discarded server-side so USGS stays the sole source of record.
- Category is encoded by glyph shape and severity by colour, and the two are independent — filtering one never changes which shapes appear. A glyph legend documents all thirteen categories and the four severity states.
- GDACS severity is joined onto EONET events by the event id each record already carries in its own GDACS source URL, so a matched event renders as one marker rather than two. An unmatched event stays "no assessment" and is never defaulted to green; absence of an assessment is not an assessment of low severity.
- EONET and GDACS are fetched concurrently with a 15-second cap on the severity overlay alone. GDACS routinely takes 7–25 seconds and sometimes exceeds the client timeout, so a slow overlay now degrades to a partial result with an explanation instead of delaying the events. Cold retrieval dropped from over 25 seconds to about 4.
- Category, severity and timeline filtering all run against the already-fetched snapshot, with no refetch. Multi-point events (a cyclone track) animate along the scrubber, drawing the passed points as a faded trail.
- Overlapping markers bucket to a grid instead of stacking invisibly; a bucket of more than one draws as a count badge in its worst contained severity, and clicking separates it into a ring.
- Fixed a country-label regression from 0.3.4: the canvas began taking an inline width that overrides the stylesheet, so a pane that had been hidden stayed collapsed to zero width until the resize observer caught up.
- Fixed `scripts/hazard-browser-check.mjs`, which had been failing since 0.3.4 because the added marker canvas made its `canvas` selector ambiguous.

## 0.3.5 (2026-09-06 UTC)

- Restored device-pixel snapping for wildfire incident and detection markers, which a prior stability refactor had accidentally dropped: their straight-edged triangle/square icons were drifting subpixel and shimmering under rotation, and jittering across the detection-cluster grid in a way that looked like inconsistent rotation.
- Markers snap to a quarter device pixel, matching the country-label fix: fine enough that the step between snap points is imperceptible, but coarse enough to damp the re-rasterization flicker.

## 0.3.4 (2026-09-06 UTC)

- Country labels are drawn as vector glyph outlines (traced from the bundled font) instead of translated canvas sprites, positioned in a dedicated SVG layer between the geography and hazard-marker canvases.
- Label position is snapped to a quarter device pixel each frame, damping the flicker from re-rasterizing anti-aliased glyph edges at an arbitrary subpixel phase without introducing a visible positional step.
- Removed the white halo/outline stroke around country names; a crisp stroke was itself a source of shimmer under rotation, and the flat ocean background gives the labels enough contrast without it.

## 0.3.3 (2026-09-06 UTC)

- Country labels keep fixed geographic anchors instead of jumping between collision offsets.
- Labels and incident/detection markers reuse rasterized images at exact projected coordinates for smooth movement. Canvas backing storage is resized only when dimensions change.
- Added a 240-frame browser regression check across globe/map views and standard/Retina pixel densities, including marker picking and glyph-cache reuse.

## 0.3.2 (2026-09-06 UTC)

- Incident and detection markers no longer shimmer under rotation; they snap to device pixels like the labels.
- Country names are no longer vetoed by markers. A label still never covers another label, but a marker cluster on its anchor is a cost rather than a refusal: the label takes a clear anchor when one exists and the least-covered otherwise, so the country carrying the most observations keeps its name. Long formal names use their atlas forms ("United States", "DR Congo").

## 0.3.1 (2026-09-06 UTC)

- Country names no longer shimmer under rotation: label text snaps to whole device pixels, so a label holds still until it has earned a full pixel of movement instead of re-rasterizing every frame.
- Restored the **Stop the local server** control in the footer. The `/api/quit` endpoint and its styling survived the fork, but no button rendered it, and the quick start pointed at a control that did not exist.

## 0.3.0 (2026-09-06 UTC)

- Optional country names on the globe and flat map, in both the earthquake view and the hazard atlas; labels drop the far side of the globe, skip event and detection markers, and travel in the shared view link.
- Fixed unstable snapshot identity: history results with tied timestamps came out of an unordered map in a different order each run, so an unchanged query produced a different content-addressed dataset ID.
- Shared views, reopened snapshots and API responses are validated before they reach state or the renderer; a snapshot carrying a `sha256` is verified against its own observations, and malformed input preserves the loaded dataset instead of drawing from it.
- Historical retrieval reports upstream requests, completed partitions and running event counts, and Cancel retrieval now cancels the job on the server rather than only abandoning the browser request. A cancelled run is never stored as a complete dataset.
- Historical intervals are normalized to UTC, reject submillisecond boundaries, and require at least one millisecond.
- Event details show source-reported uncertainty and quality: horizontal, depth and magnitude error, azimuthal gap, travel-time residual RMS, nearest-station distance and stations used, distinguishing unavailable from zero.
- Depth sections take a custom great-circle transect with an editable corridor width, drawn on the globe and carried in shared views and export metadata; the section chart scales to the observed depths and pages its event list.
- Event detail responses are cached for five minutes and invalidated when USGS revises the event, instead of being kept forever.
- Table pagination clamps when results shrink, so a narrowed replay or filter no longer shows an empty page.
- `npm run test:browser` builds the real binary, runs it on an ephemeral port against a temporary database, and drives these paths end to end.
## 0.2.0 (2026-09-06 UTC)

- Multi-hazard atlas: NASA EONET curated incidents and FIRMS thermal detections beside USGS earthquakes, with proximity association and immutable snapshots.
- Attribution links to the repository instead of publishing an email address, and states that the project is independent of the USGS.
- The release string is single-sourced from `package.json` and reaches Go through `-ldflags`; an unflagged build reports `dev`.
- Colour moved to CSS custom properties with a dark theme, and depth now uses one sequential light-to-dark ramp instead of three unrelated hues.
- Event table sorts from its column headers with `aria-sort`, across five columns in both directions.
- The globe accepts the keyboard: arrows rotate, +/- zoom, N steps through visible markers, Enter opens one, and each landing is announced.
- Charts bin time by the loaded span (hourly, six-hourly or daily), trim empty magnitude bins, and draw real axes scaled to the data.
- Interface split into memoised components so rotation no longer re-renders the table and charts sixty times a second.
- Fixed the region preset whose displayed option cleared the region it named.
- Fixed list reconciliation: keyed rows no longer mispair selection state when sorting or paging.
- Stopping the server moved out of the reference links; felt-report fields collapse to one sentence when nothing was reported.
- Saving a 20,000-event dataset is about 38% faster through prepared statements; the response cache evicts its oldest entry rather than an arbitrary one.

## 0.1.0 (2026-09-06 UTC)

- Initial local Earthquake Observatory application and offline USGS snapshot.
- Selectable current activity areas coordinated with globe and event filters.
- Reproducible source build and macOS/Windows release archives.
