import { TestBed } from '@angular/core/testing';

import { SectorLeaderboardRow } from '../../core/api/generated/models/sector-leaderboard-row';
import {
  MatrixRow,
  MatrixStrategyColumn,
  MatrixViewComponent,
} from './matrix-view.component';
import { mapSectorHeatmap } from './sector-heatmap.mapper';

const SECTOR_FIXTURE: SectorLeaderboardRow[] = [
  {
    rank: 1,
    sector_id: 99,
    sector_name: 'SmallSector',
    stock_count: 1,
    trade_count: 2,
    composite_score: 9.9,
    avg_win_rate_pct: 100,
    median_sharpe: 4.5,
    avg_profit_factor: 5.0,
    insufficient_data: true,
    score_breakdown: {
      normalisation: 'zscore',
      sharpe_component: 1,
      pf_component: 1,
      win_rate_component: 1,
      drawdown_penalty: 0,
    },
  },
  {
    rank: 2,
    sector_id: 1,
    sector_name: 'IT',
    stock_count: 12,
    trade_count: 180,
    composite_score: 1.85,
    avg_win_rate_pct: 58.4,
    median_sharpe: 1.62,
    avg_profit_factor: 1.9,
    insufficient_data: false,
    score_breakdown: {
      normalisation: 'zscore',
      sharpe_component: 0.9,
      pf_component: 0.6,
      win_rate_component: 0.5,
      drawdown_penalty: -0.15,
    },
  },
];

describe('Analytics Module', () => {
  it('SectorHeatmap never ranks insufficient_data first and prints numeric labels', () => {
    const model = mapSectorHeatmap(SECTOR_FIXTURE, 'composite_score');
    expect(model.rows[0]?.row.sector_name).toBe('IT');
    expect(model.rows[1]?.row.sector_name).toBe('SmallSector');
    expect(model.rows[1]?.cells.composite_score.insufficientData).toBeTrue();
    expect(model.rows[0]?.cells.composite_score.label).toBe('1.85');
    expect(model.rows[0]?.cells.avg_win_rate_pct.label).toBe('58.40%');
  });

  it('MatrixView renders 500x8 rows, scrolls < 100ms, and opens/closes drawer', async () => {
    await TestBed.configureTestingModule({
      imports: [MatrixViewComponent],
    }).compileComponents();

    const strategies: MatrixStrategyColumn[] = Array.from({ length: 8 }, (_, i) => ({
      strategyId: `s-${i}`,
      strategyName: `Strat ${i}`,
    }));

    const rows: MatrixRow[] = Array.from({ length: 500 }, (_, r) => {
      const cells: MatrixRow['cells'] = {};
      for (const s of strategies) {
        cells[s.strategyId] = {
          strategyId: s.strategyId,
          strategyName: s.strategyName,
          symbol: `SYM${String(r).padStart(3, '0')}`,
          score: Number((1 + ((r + 1) % 10) * 0.1).toFixed(2)),
          returnPct: 5.5,
          breakdown: {
            normalisation: 'zscore',
            sharpe_component: 0.8,
            pf_component: 0.5,
            win_rate_component: 0.4,
            drawdown_penalty: -0.1,
          },
        };
      }
      return { symbol: `SYM${String(r).padStart(3, '0')}`, cells };
    });

    const fixture = TestBed.createComponent(MatrixViewComponent);
    fixture.componentRef.setInput('strategies', strategies);
    fixture.componentRef.setInput('rows', rows);
    fixture.detectChanges();

    const viewport = fixture.nativeElement.querySelector(
      '[data-testid="matrix-viewport"]',
    ) as HTMLElement;

    const t0 = performance.now();
    viewport.scrollTop = 4200;
    viewport.dispatchEvent(new Event('scroll'));
    fixture.detectChanges();
    const scrollMs = performance.now() - t0;
    expect(scrollMs).toBeLessThan(100);

    // Click first visible cell -> opens score breakdown drawer
    const cellBtn = fixture.nativeElement.querySelector('.cell-btn') as HTMLButtonElement;
    cellBtn.click();
    fixture.detectChanges();

    const drawer = fixture.nativeElement.querySelector(
      '[data-testid="score-breakdown-drawer"]',
    ) as HTMLElement;
    expect(drawer).toBeTruthy();
    expect(drawer.textContent).toContain('zscore');

    // Escape closes drawer
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
    fixture.detectChanges();
    expect(
      fixture.nativeElement.querySelector('[data-testid="score-breakdown-drawer"]'),
    ).toBeNull();
  });
});
