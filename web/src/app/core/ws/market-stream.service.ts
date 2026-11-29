import { DOCUMENT } from '@angular/common';
import {
  DestroyRef,
  Injectable,
  InjectionToken,
  inject,
  signal,
} from '@angular/core';
import { toObservable } from '@angular/core/rxjs-interop';
import { Observable, Subject, filter } from 'rxjs';

import { UiStore } from '../state/ui.store';
import {
  ClientMessage,
  ConnectionState,
  Frame,
  FrameType,
  parseFrame,
} from './frames';

export interface WebSocketLike {
  readonly readyState: number;
  onopen: ((ev: Event) => unknown) | null;
  onmessage: ((ev: MessageEvent<string>) => unknown) | null;
  onerror: ((ev: Event) => unknown) | null;
  onclose: ((ev: CloseEvent) => unknown) | null;
  send(data: string): void;
  close(code?: number, reason?: string): void;
}

export type WebSocketFactory = (url: string) => WebSocketLike;

export interface WsConfig {
  url: string;
  baseReconnectMs: number;
  maxReconnectMs: number;
  jitterRatio: number;
  heartbeatIntervalMs: number;
  heartbeatTimeoutMs: number;
  autoConnect: boolean;
}

export const DEFAULT_WS_CONFIG: WsConfig = {
  url: '/ws/market-stream',
  baseReconnectMs: 1000,
  maxReconnectMs: 30000,
  jitterRatio: 0.3,
  heartbeatIntervalMs: 25000,
  heartbeatTimeoutMs: 10000,
  autoConnect: true,
};

export const WS_CONFIG = new InjectionToken<WsConfig>('WS_CONFIG', {
  providedIn: 'root',
  factory: () => DEFAULT_WS_CONFIG,
});

export const WS_SOCKET_FACTORY = new InjectionToken<WebSocketFactory>(
  'WS_SOCKET_FACTORY',
  {
    providedIn: 'root',
    factory: () => (url: string) => new WebSocket(url),
  },
);

export interface WatchIntent {
  stock: string;
  tf: string;
  strategyId?: string;
}

const WS_OPEN = 1;
const PRIMARY_SLOT = '__primary__';

@Injectable({ providedIn: 'root' })
export class MarketStreamService {
  private readonly config = inject(WS_CONFIG);
  private readonly socketFactory = inject(WS_SOCKET_FACTORY);
  private readonly doc = inject(DOCUMENT);
  private readonly uiStore = inject(UiStore);
  private readonly destroyRef = inject(DestroyRef);

  private readonly _connectionState = signal<ConnectionState>('offline');
  readonly connectionState = this._connectionState.asReadonly();
  readonly connectionState$ = toObservable(this._connectionState);

  private readonly frameSubject = new Subject<Frame>();
  readonly frame$: Observable<Frame> = this.frameSubject.asObservable();

  private readonly slots = new Map<string, WatchIntent>();
  private subscribedByStock = new Map<string, WatchIntent>();

  private socket: WebSocketLike | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private heartbeatTimer: ReturnType<typeof setInterval> | null = null;
  private heartbeatTimeoutTimer: ReturnType<typeof setTimeout> | null = null;

  private reconnectAttempt = 0;
  private lastSeq: number | null = null;
  private pausedByVisibility = false;
  private intentionalClose = false;

  private readonly onVisibilityChange = (): void => {
    if (this.doc.hidden) {
      this.pauseForHiddenTab();
    } else {
      this.resumeFromVisibleTab();
    }
  };

  constructor() {
    this.doc.addEventListener('visibilitychange', this.onVisibilityChange);
    this.destroyRef.onDestroy(() => {
      this.doc.removeEventListener('visibilitychange', this.onVisibilityChange);
      this.disconnect();
      this.frameSubject.complete();
    });

    if (this.config.autoConnect && !this.doc.hidden) {
      this.connect();
    }
  }

  connect(): void {
    if (this.socket && this.socket.readyState <= WS_OPEN) {
      return;
    }

    this.clearReconnectTimer();
    this.intentionalClose = false;
    this.pausedByVisibility = false;

    if (this._connectionState() === 'offline') {
      this._connectionState.set('connecting');
    }

    const url = this.resolveWsUrl(this.config.url);
    const ws = this.socketFactory(url);
    this.socket = ws;

    ws.onopen = () => {
      if (this.socket !== ws) {
        return;
      }
      this.reconnectAttempt = 0;
      this.lastSeq = null;
      this._connectionState.set('live');
      this.startHeartbeat();
      this.replayAllIntents();
    };

    ws.onmessage = (event: MessageEvent<string>) => {
      if (this.socket !== ws || this.doc.hidden || this.pausedByVisibility) {
        return;
      }
      this.resetHeartbeatTimeout();
      const frame = parseFrame(event.data);
      if (!frame) {
        return;
      }
      this.handleSeqTracking(frame);
      this.frameSubject.next(frame);
    };

    ws.onerror = () => {
      if (this.socket !== ws) {
        return;
      }
      if (this._connectionState() === 'live') {
        this._connectionState.set('degraded');
      }
    };

    ws.onclose = () => {
      if (this.socket !== ws) {
        return;
      }
      this.socket = null;
      this.stopHeartbeat();

      if (this.intentionalClose || this.pausedByVisibility) {
        this._connectionState.set('offline');
        return;
      }

      this._connectionState.set('degraded');
      this.scheduleReconnect();
    };
  }

  disconnect(): void {
    this.intentionalClose = true;
    this.clearReconnectTimer();
    this.stopHeartbeat();
    if (this.socket) {
      const ws = this.socket;
      this.socket = null;
      ws.close(1000, 'client_disconnect');
    }
    this._connectionState.set('offline');
  }

  /**
   * Declarative primary-view subscription.
   * Replaces the primary slot intent and diffs against active socket subscriptions.
   */
  watch(stock: string, tf: string, strategyId?: string): () => void {
    return this.watchSlot(PRIMARY_SLOT, stock, tf, strategyId);
  }

  watchSlot(
    slotId: string,
    stock: string,
    tf: string,
    strategyId?: string,
  ): () => void {
    const normalizedStock = stock.trim().toUpperCase();
    if (!normalizedStock) {
      return () => undefined;
    }

    this.slots.set(slotId, {
      stock: normalizedStock,
      tf,
      strategyId,
    });
    this.reconcileIntents();

    return () => this.unwatchSlot(slotId);
  }

  unwatchSlot(slotId: string): void {
    if (this.slots.delete(slotId)) {
      this.reconcileIntents();
    }
  }

  framesFor$<T extends FrameType>(
    stock: string,
    ...types: T[]
  ): Observable<Extract<Frame, { type: T }>> {
    const normalized = stock.trim().toUpperCase();
    const typeSet = new Set<FrameType>(types);
    return this.frame$.pipe(
      filter((frame): frame is Extract<Frame, { type: T }> => {
        if (typeSet.size > 0 && !typeSet.has(frame.type)) {
          return false;
        }
        if ('stock' in frame && typeof frame.stock === 'string') {
          return frame.stock.toUpperCase() === normalized;
        }
        return false;
      }),
    );
  }

  private reconcileIntents(): void {
    const desired = this.computeDesiredByStock();

    // Unsubscribe stocks no longer desired.
    for (const stock of this.subscribedByStock.keys()) {
      if (!desired.has(stock)) {
        this.send({ type: 'UNSUBSCRIBE_VIEW', stock });
        this.subscribedByStock.delete(stock);
      }
    }

    // Subscribe new or changed stocks.
    for (const [stock, intent] of desired.entries()) {
      const prev = this.subscribedByStock.get(stock);
      if (
        prev &&
        prev.tf === intent.tf &&
        prev.strategyId === intent.strategyId
      ) {
        continue;
      }

      this.send({
        type: 'SUBSCRIBE_VIEW',
        stock: intent.stock,
        tf: intent.tf,
        ...(intent.strategyId ? { strategy_id: intent.strategyId } : {}),
      });
      this.subscribedByStock.set(stock, intent);
    }
  }

  private replayAllIntents(): void {
    this.subscribedByStock.clear();
    const desired = this.computeDesiredByStock();
    for (const [stock, intent] of desired.entries()) {
      this.send({
        type: 'SUBSCRIBE_VIEW',
        stock: intent.stock,
        tf: intent.tf,
        ...(intent.strategyId ? { strategy_id: intent.strategyId } : {}),
      });
      this.subscribedByStock.set(stock, intent);
    }
  }

  private computeDesiredByStock(): Map<string, WatchIntent> {
    const desired = new Map<string, WatchIntent>();
    for (const intent of this.slots.values()) {
      desired.set(intent.stock, intent);
    }
    return desired;
  }

  private handleSeqTracking(frame: Frame): void {
    if (frame.type === 'SNAPSHOT') {
      this.lastSeq = frame.seq;
      if (this._connectionState() === 'degraded') {
        this._connectionState.set('live');
      }
      return;
    }

    if (this.lastSeq !== null && frame.seq > this.lastSeq + 1) {
      this.lastSeq = frame.seq;
      this._connectionState.set('degraded');
      this.requestSnapshotsForActiveIntents();
      return;
    }

    this.lastSeq = frame.seq;
  }

  private requestSnapshotsForActiveIntents(): void {
    const desired = this.computeDesiredByStock();
    for (const intent of desired.values()) {
      this.send({
        type: 'SUBSCRIBE_VIEW',
        stock: intent.stock,
        tf: intent.tf,
        ...(intent.strategyId ? { strategy_id: intent.strategyId } : {}),
      });
    }
  }

  private pauseForHiddenTab(): void {
    if (this.pausedByVisibility) {
      return;
    }
    this.pausedByVisibility = true;
    this.clearReconnectTimer();
    this.stopHeartbeat();
    if (this.socket) {
      const ws = this.socket;
      this.socket = null;
      ws.close(1000, 'tab_hidden');
    }
    this._connectionState.set('offline');
  }

  private resumeFromVisibleTab(): void {
    if (!this.pausedByVisibility) {
      return;
    }
    this.pausedByVisibility = false;
    this.connect();
  }

  private scheduleReconnect(): void {
    if (this.reconnectTimer !== null) {
      return;
    }

    const exp = Math.min(
      this.config.maxReconnectMs,
      this.config.baseReconnectMs * Math.pow(2, this.reconnectAttempt),
    );
    this.reconnectAttempt += 1;

    const jitter =
      1 -
      this.config.jitterRatio / 2 +
      Math.random() * this.config.jitterRatio;
    const delayMs = Math.max(50, Math.round(exp * jitter));

    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (!this.pausedByVisibility && !this.intentionalClose) {
        this.connect();
      }
    }, delayMs);
  }

  private clearReconnectTimer(): void {
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
  }

  private startHeartbeat(): void {
    this.stopHeartbeat();
    if (this.config.heartbeatIntervalMs <= 0) {
      return;
    }

    this.heartbeatTimer = setInterval(() => {
      if (!this.socket || this.socket.readyState !== WS_OPEN) {
        return;
      }
      this.send({ type: 'PING' });
      this.armHeartbeatTimeout();
    }, this.config.heartbeatIntervalMs);
  }

  private armHeartbeatTimeout(): void {
    this.resetHeartbeatTimeout();
    if (this.config.heartbeatTimeoutMs <= 0) {
      return;
    }

    this.heartbeatTimeoutTimer = setTimeout(() => {
      if (this.socket) {
        this._connectionState.set('degraded');
        this.socket.close(4000, 'heartbeat_timeout');
      }
    }, this.config.heartbeatTimeoutMs);
  }

  private resetHeartbeatTimeout(): void {
    if (this.heartbeatTimeoutTimer !== null) {
      clearTimeout(this.heartbeatTimeoutTimer);
      this.heartbeatTimeoutTimer = null;
    }
  }

  private stopHeartbeat(): void {
    if (this.heartbeatTimer !== null) {
      clearInterval(this.heartbeatTimer);
      this.heartbeatTimer = null;
    }
    this.resetHeartbeatTimeout();
  }

  private send(msg: ClientMessage): void {
    if (this.socket && this.socket.readyState === WS_OPEN) {
      this.socket.send(JSON.stringify(msg));
    }
  }

  private resolveWsUrl(rawUrl: string): string {
    let resolved = rawUrl;
    if (!rawUrl.startsWith('ws://') && !rawUrl.startsWith('wss://')) {
      const loc = this.doc.location;
      if (loc && loc.host) {
        const proto = loc.protocol === 'https:' ? 'wss:' : 'ws:';
        resolved = `${proto}//${loc.host}${rawUrl.startsWith('/') ? rawUrl : `/${rawUrl}`}`;
      }
    }

    const token = this.uiStore.devToken();
    if (token) {
      const sep = resolved.includes('?') ? '&' : '?';
      resolved = `${resolved}${sep}token=${encodeURIComponent(token)}`;
    }
    return resolved;
  }
}
