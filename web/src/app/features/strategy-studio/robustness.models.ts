export type ParamValue = number | string | boolean;

export interface MetricMap {
  sharpe?: number | null;
  net_pnl?: number | null;
  profit_factor?: number | null;
  total_trades?: number | null;
  max_drawdown_pct?: number | null;
  [key: string]: number | null | undefined;
}

export interface WalkForwardFold {
  fold: number;
  params: Record<string, ParamValue>;
  is_bars: number;
  oos_bars: number;
  is_from: string;
  is_to: string;
  oos_from: string;
  oos_to: string;
  is_metrics: MetricMap | null;
  oos_metrics: MetricMap | null;
  degradation: number | null;
}

export interface WalkForwardSummary {
  total_runs?: number;
  grid_size?: number;
  total_is_trades?: number;
  total_oos_trades?: number;
  median_is_sharpe?: number | null;
  median_oos_sharpe?: number | null;
  median_is_profit_factor?: number | null;
  median_oos_profit_factor?: number | null;
  [key: string]: number | null | undefined;
}

export interface WalkForwardBlock {
  status: string;
  mode: string;
  is_pct: number;
  num_folds: number;
  overfit_flag: boolean;
  summary: WalkForwardSummary;
  folds: WalkForwardFold[];
  ranked: WalkForwardFold[];
}

/** Per-fold walk-forward optimisation: parameters chosen on IS, judged on OOS. */
export interface SelectionRow {
  fold: number;
  params: Record<string, ParamValue>;
  is_metrics: MetricMap | null;
  oos_metrics: MetricMap | null;
  degradation: number | null;
  oos_from: string;
  oos_to: string;
}

export interface SelectionSummary {
  metric: string;
  folds: number;
  median_oos_metric: number | null;
  total_oos_net_pnl: number | null;
  most_common_params: Record<string, ParamValue>;
  stability: number | null;
}

export interface SensitivityCell {
  params: Record<string, ParamValue>;
  is: number | null;
  oos: number | null;
  oos_net_pnl: number | null;
  x?: ParamValue;
  y?: ParamValue;
}

export interface SensitivityPoint {
  value: ParamValue;
  is: number | null;
  oos: number | null;
  oos_net_pnl: number | null;
}

export interface SensitivityMarginal {
  value: ParamValue;
  oos: number | null;
  is: number | null;
}

export interface Sensitivity {
  metric: string;
  kind: 'heatmap' | 'line' | 'marginal' | 'none';
  params: string[];
  param?: string;
  x_param?: string;
  y_param?: string;
  x_values?: ParamValue[];
  y_values?: ParamValue[];
  cells: SensitivityCell[];
  points?: SensitivityPoint[];
  marginals?: Record<string, SensitivityMarginal[]>;
}

export interface Percentiles {
  mean?: number;
  min?: number;
  max?: number;
  worst?: number;
  p5?: number;
  p25?: number;
  p50?: number;
  p75?: number;
  p95?: number;
  [key: string]: number | undefined;
}

export interface EquityBandPoint {
  step: number;
  p5: number;
  p25: number;
  p50: number;
  p75: number;
  p95: number;
}

export interface BootstrapResult {
  trades: number;
  iterations: number;
  seed: number;
  probability_of_profit: number | null;
  net_pnl: Percentiles | null;
  max_drawdown_pct: Percentiles | null;
  equity_band: EquityBandPoint[];
}

export interface OosWindow {
  fold: number;
  from: string;
  to: string;
}

export interface RobustnessReport {
  status: string;
  version_id: string;
  symbol: string;
  timeframe: string;
  from: string;
  to: string;
  elapsed_ms: number;
  walkforward: WalkForwardBlock;
  selection: SelectionRow[];
  selection_summary: SelectionSummary;
  best_params: Record<string, ParamValue>;
  sensitivity: Sensitivity;
  bootstrap: BootstrapResult;
  oos_windows: OosWindow[];
}
