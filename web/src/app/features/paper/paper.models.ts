import { DeployPaperRequest } from '../../core/api/generated/models/deploy-paper-request';
import { PaperDeployment } from '../../core/api/generated/models/paper-deployment';
import { PaperDeploymentDetail } from '../../core/api/generated/models/paper-deployment-detail';
import { PaperPosition } from '../../core/api/generated/models/paper-position';
import { PaperWallet } from '../../core/api/generated/models/paper-wallet';

export type {
  DeployPaperRequest,
  PaperDeployment,
  PaperDeploymentDetail,
  PaperPosition,
  PaperWallet,
};

export type PaperStatus = PaperDeployment['status'];

export interface PaperTrade {
  id: string;
  deployment_id: string;
  order_id?: string;
  symbol?: string;
  side: 'BUY' | 'SELL' | 'LONG' | 'SHORT';
  qty: number;
  price: number;
  net_pnl?: number;
  executed_at: string;
  isNew?: boolean;
}

export interface PaperTradesPage {
  trades: PaperTrade[];
  next_cursor?: string;
  has_more: boolean;
}

export interface PaperRiskBreach {
  rule: string;
  message: string;
  at: string;
}

export interface PaperRiskSummary {
  limits: {
    max_daily_loss_pct?: number;
    max_drawdown_pct?: number;
    max_positions?: number;
    cooldown_minutes?: number;
  };
  breaches_today: PaperRiskBreach[];
  in_cooldown: boolean;
  cooldown_until?: string;
}

export interface PaperEquityCurveResponse {
  points: Array<{
    time: string | number;
    equity: number;
    drawdown_pct?: number;
  }>;
}

export interface PaperSummaryResponse {
  deployments?: PaperDeployment[];
  total_equity?: number;
  day_pnl?: number;
}

export interface PaperStatsSnapshot {
  deploymentId: string;
  equity: number;
  winRatePct: number | null;
  trades: number;
  dayPnl: number;
  istDayBoundary?: string;
}
