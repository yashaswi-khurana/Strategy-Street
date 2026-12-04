# Summary: SS-053 — Strategy Studio ML Controls & Calibration Dashboard

- **Outcome:** Added an ML controls panel to Strategy Studio (validated config
  with save/version), baseline-vs-ML, confidence buckets, reliability diagram,
  probabilistic-stop explanation, stop calibration and risk-of-ruin panels.
  Chart markers are colored by confidence and the tooltip shows calibrated
  probability, EV, stop price/distance, P(stop) and max loss.
- **Key decisions:** a standalone OnPush component fed by a typed `MlResults`
  input keeps it testable and reusable; existing marker behavior remains
  backward-compatible when confidence fields are absent.
- **Verification:**
  - `cd web && npx tsc --noEmit -p tsconfig.app.json` -> clean.
  - `cd web && npx tsc --noEmit -p tsconfig.spec.json` -> clean.
  - `cd web && npm test -- --watch=false --browsers=ChromeHeadless` -> 80 SUCCESS.
  - `cd web && npm run build` -> success (pre-existing CSS budget warnings only).
- **Assumptions / gaps:** the component consumes results from its parent; a
  dedicated API endpoint/state wiring is not added because the issue scopes UI
  and API types, not training/execution.
- **Follow-ups (out of scope):** F&O UI (SS-054), live promotion controls,
  screenshot/golden tests in CI.
