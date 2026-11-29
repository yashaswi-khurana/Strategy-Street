import { SectorLeaderboardRow } from '../../core/api/generated/models/sector-leaderboard-row';
import {
  formatCount,
  formatPct,
  formatRatio,
  isMissingMetric,
} from '../../shared/metric-value/metric-format';

export type HeatmapMetricKey =
  | 'composite_score'
  | 'avg_win_rate_pct'
  | 'median_sharpe'
  | 'avg_profit_factor'
  | 'trade_count';

export interface HeatmapCell {
  sectorId: number | null;
  sectorName: string;
  metric: HeatmapMetricKey;
  value: number | null;
  label: string;
  colour: string;
  tooltip: string;
  insufficientData: boolean;
}

export interface SectorHeatmapModel {
  min: number;
  max: number;
  rows: Array<{
    row: SectorLeaderboardRow;
    cells: Record<HeatmapMetricKey, HeatmapCell>;
  }>;
}

export const HEATMAP_METRICS: ReadonlyArray<{
  key: HeatmapMetricKey;
  label: string;
}> = [
  { key: 'composite_score', label: 'Score' },
  { key: 'avg_win_rate_pct', label: 'Win %' },
  { key: 'median_sharpe', label: 'Median Sharpe' },
  { key: 'avg_profit_factor', label: 'Profit Factor' },
  { key: 'trade_count', label: 'Trades' },
];

function extractMetric(
  row: SectorLeaderboardRow,
  metric: HeatmapMetricKey,
): number | null {
  switch (metric) {
    case 'composite_score':
      return row.composite_score;
    case 'avg_win_rate_pct':
      return row.avg_win_rate_pct;
    case 'median_sharpe':
      return row.median_sharpe;
    case 'avg_profit_factor':
      return row.avg_profit_factor ?? null;
    case 'trade_count':
      return row.trade_count;
  }
}

function formatCellLabel(
  metric: HeatmapMetricKey,
  value: number | null,
): string {
  switch (metric) {
    case 'avg_win_rate_pct':
      return formatPct(value);
    case 'trade_count':
      return formatCount(value);
    default:
      return formatRatio(value);
  }
}

function interpolateAccessibleColour(t: number): string {
  const clamped = Math.min(1, Math.max(0, t));
  // Accessible blue-amber-emerald scale on dark surface with high text contrast.
  const alpha = (0.14 + clamped * 0.34).toFixed(2);
  if (clamped < 0.35) {
    return `rgba(239, 68, 68, ${alpha})`;
  }
  if (clamped < 0.65) {
    return `rgba(245, 158, 11, ${alpha})`;
  }
  return `rgba(34, 197, 94, ${alpha})`;
}

export function mapSectorHeatmap(
  inputRows: readonly SectorLeaderboardRow[],
  scaleMetric: HeatmapMetricKey = 'composite_score',
): SectorHeatmapModel {
  // Never rank insufficient_data sectors first.
  const sortedRows = [...inputRows].sort((a, b) => {
    if (a.insufficient_data !== b.insufficient_data) {
      return a.insufficient_data ? 1 : -1;
    }
    return a.rank - b.rank;
  });

  const validValues = sortedRows
    .filter((r) => !r.insufficient_data)
    .map((r) => extractMetric(r, scaleMetric))
    .filter((v): v is number => !isMissingMetric(v));

  const min = validValues.length > 0 ? Math.min(...validValues) : 0;
  const max = validValues.length > 0 ? Math.max(...validValues) : 1;
  const span = max - min || 1;

  const rows = sortedRows.map((row) => {
    const cells = {} as Record<HeatmapMetricKey, HeatmapCell>;
    for (const m of HEATMAP_METRICS) {
      const value = extractMetric(row, m.key);
      const label = formatCellLabel(m.key, value);
      const norm =
        !row.insufficient_data && !isMissingMetric(value)
          ? (value - min) / span
          : 0;
      const colour = row.insufficient_data
        ? 'repeating-linear-gradient(45deg, rgba(100,116,139,0.18), rgba(100,116,139,0.18) 6px, rgba(30,41,59,0.35) 6px, rgba(30,41,59,0.35) 12px)'
        : interpolateAccessibleColour(norm);

      cells[m.key] = {
        sectorId: row.sector_id ?? null,
        sectorName: row.sector_name,
        metric: m.key,
        value,
        label,
        colour,
        tooltip: row.insufficient_data
          ? `${row.sector_name}: Insufficient data (${row.stock_count} stocks, ${row.trade_count} trades)`
          : `${row.sector_name} — ${m.label}: ${label} (relative within this run)`,
        insufficientData: row.insufficient_data,
      };
    }
    return { row, cells };
  });

  return { min, max, rows };
}
