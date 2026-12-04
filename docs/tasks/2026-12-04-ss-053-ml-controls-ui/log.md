# Implementation Log: SS-053 — ML Controls & Calibration UI

## T1: Config form
- Added `web/src/app/features/strategy-studio/ml-controls.component.ts` with
  mode, capital, max positions, confidence threshold, sizing, stop, add-on
  controls and model version. Validation blocks save; saved configs are
  versioned in localStorage.

## T2: Results panels
- Baseline vs ML table, confidence buckets, reliability bars, probabilistic-stop
  card and risk-of-ruin table; empty state when no results.

## T3: Chart confidence
- Extended `TradeMarker` with optional confidence/stop fields; added
  `confidenceColor` and `markerTooltip`; adapter colors markers by confidence and
  the chart tooltip explains probability/stop/max loss.

## T4: Verification
- `cd web && npx tsc --noEmit -p tsconfig.app.json` -> clean.
- `cd web && npx tsc --noEmit -p tsconfig.spec.json` -> clean.
- `cd web && npm test -- --watch=false --browsers=ChromeHeadless` -> 80 SUCCESS.
- `cd web && npm run build` -> success (only pre-existing CSS budget warnings).

## Plan check
Matches plan. Test fix: the Strategy Studio spec's ActivatedRoute mock lacked
`queryParams`, and StockStore now makes API calls; the spec flushes them so the
suite is green.
