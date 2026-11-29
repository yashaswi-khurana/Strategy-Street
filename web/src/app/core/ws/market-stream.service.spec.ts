import { DOCUMENT } from '@angular/common';
import { TestBed, fakeAsync, tick } from '@angular/core/testing';

import {
  MarketStreamService,
  WS_CONFIG,
  WS_SOCKET_FACTORY,
  WebSocketLike,
  WsConfig,
} from './market-stream.service';
import { ClientMessage, Frame } from './frames';

class FakeWebSocket implements WebSocketLike {
  readyState = 0; // CONNECTING
  onopen: ((ev: Event) => unknown) | null = null;
  onmessage: ((ev: MessageEvent<string>) => unknown) | null = null;
  onerror: ((ev: Event) => unknown) | null = null;
  onclose: ((ev: CloseEvent) => unknown) | null = null;

  readonly sent: string[] = [];
  closeCalls: Array<{ code?: number; reason?: string }> = [];

  constructor(public readonly url: string) {}

  send(data: string): void {
    this.sent.push(data);
  }

  close(code?: number, reason?: string): void {
    this.closeCalls.push({ code, reason });
    this.readyState = 3; // CLOSED
    this.onclose?.(new CloseEvent('close', { code: code ?? 1000, reason: reason ?? '' }));
  }

  emitOpen(): void {
    this.readyState = 1; // OPEN
    this.onopen?.(new Event('open'));
  }

  emitMessage(frame: Frame): void {
    this.onmessage?.(new MessageEvent('message', { data: JSON.stringify(frame) }));
  }

  emitUnexpectedClose(): void {
    this.readyState = 3;
    this.onclose?.(new CloseEvent('close', { code: 1006, reason: 'abnormal' }));
  }

  parsedSent(): ClientMessage[] {
    return this.sent.map((raw) => JSON.parse(raw) as ClientMessage);
  }
}

describe('MarketStreamService', () => {
  let sockets: FakeWebSocket[];
  let hiddenFlag: boolean;
  let fakeDoc: Document;
  let service: MarketStreamService;

  const testConfig: WsConfig = {
    url: '/ws/market-stream',
    baseReconnectMs: 100,
    maxReconnectMs: 1000,
    jitterRatio: 0,
    heartbeatIntervalMs: 5000,
    heartbeatTimeoutMs: 1000,
    autoConnect: true,
  };

  beforeEach(() => {
    sockets = [];
    hiddenFlag = false;

    const realDoc = document;
    const listeners = new Map<string, Set<EventListenerOrEventListenerObject>>();
    fakeDoc = {
      get hidden() {
        return hiddenFlag;
      },
      location: realDoc.location,
      addEventListener(type: string, listener: EventListenerOrEventListenerObject) {
        if (!listeners.has(type)) {
          listeners.set(type, new Set());
        }
        listeners.get(type)?.add(listener);
      },
      removeEventListener(type: string, listener: EventListenerOrEventListenerObject) {
        listeners.get(type)?.delete(listener);
      },
      dispatchEvent(event: Event) {
        const set = listeners.get(event.type);
        if (set) {
          for (const fn of set) {
            if (typeof fn === 'function') {
              fn(event);
            } else {
              fn.handleEvent(event);
            }
          }
        }
        return true;
      },
    } as unknown as Document;

    TestBed.configureTestingModule({
      providers: [
        MarketStreamService,
        { provide: WS_CONFIG, useValue: testConfig },
        {
          provide: WS_SOCKET_FACTORY,
          useValue: (url: string) => {
            const ws = new FakeWebSocket(url);
            sockets.push(ws);
            return ws;
          },
        },
        { provide: DOCUMENT, useValue: fakeDoc },
      ],
    });

    service = TestBed.inject(MarketStreamService);
  });

  afterEach(() => {
    service.disconnect();
  });

  it('transitions connecting -> live on open and offline on disconnect', () => {
    expect(service.connectionState()).toBe('connecting');
    expect(sockets.length).toBe(1);

    sockets[0]!.emitOpen();
    expect(service.connectionState()).toBe('live');

    service.disconnect();
    expect(service.connectionState()).toBe('offline');
  });

  it('diffs watch intents and deduplicates repeated calls for the same symbol', () => {
    const ws = sockets[0]!;
    ws.emitOpen();

    service.watch('TCS', '5m');
    service.watch('TCS', '5m'); // duplicate -> no-op
    service.watch('INFY', '5m');

    expect(ws.parsedSent()).toEqual([
      { type: 'SUBSCRIBE_VIEW', stock: 'TCS', tf: '5m' },
      { type: 'UNSUBSCRIBE_VIEW', stock: 'TCS' },
      { type: 'SUBSCRIBE_VIEW', stock: 'INFY', tf: '5m' },
    ]);
  });

  it('reconnects with backoff and replays the full intent set on open', fakeAsync(() => {
    const ws1 = sockets[0]!;
    ws1.emitOpen();
    service.watch('TCS', '5m');
    ws1.sent.length = 0;

    ws1.emitUnexpectedClose();
    expect(service.connectionState()).toBe('degraded');

    tick(100);
    expect(sockets.length).toBe(2);

    const ws2 = sockets[1]!;
    ws2.emitOpen();
    expect(service.connectionState()).toBe('live');
    expect(ws2.parsedSent()).toEqual([
      { type: 'SUBSCRIBE_VIEW', stock: 'TCS', tf: '5m' },
    ]);
    service.disconnect();
  }));

  it('detects seq gaps, marks degraded, re-requests SNAPSHOT, and clears degraded on SNAPSHOT', () => {
    const ws = sockets[0]!;
    ws.emitOpen();
    service.watch('TCS', '5m');
    ws.sent.length = 0;

    ws.emitMessage({
      type: 'SNAPSHOT',
      seq: 1,
      ts: '2026-11-29T03:45:00Z',
      stock: 'TCS',
      tf: '5m',
      candles: [],
    });
    ws.emitMessage({
      type: 'CANDLE',
      seq: 2,
      ts: '2026-11-29T03:46:00Z',
      stock: 'TCS',
      tf: '5m',
      candle: {
        stock_id: 1,
        bucket_time: '2026-11-29T03:45:00Z',
        open: '100',
        high: '101',
        low: '99',
        close: '100.5',
        volume: 10,
      },
    });
    expect(service.connectionState()).toBe('live');

    // Missing seq=3 -> gap!
    ws.emitMessage({
      type: 'TICK',
      seq: 4,
      ts: '2026-11-29T03:46:05Z',
      stock: 'TCS',
      ltp: 101,
    });

    expect(service.connectionState()).toBe('degraded');
    expect(ws.parsedSent()).toEqual([
      { type: 'SUBSCRIBE_VIEW', stock: 'TCS', tf: '5m' },
    ]);

    // Fresh SNAPSHOT restores live state
    ws.emitMessage({
      type: 'SNAPSHOT',
      seq: 5,
      ts: '2026-11-29T03:46:06Z',
      stock: 'TCS',
      tf: '5m',
      candles: [],
    });
    expect(service.connectionState()).toBe('live');
  });

  it('pauses on visibilitychange hidden and resumes when visible', () => {
    const ws1 = sockets[0]!;
    ws1.emitOpen();
    service.watch('TCS', '5m');

    const received: Frame[] = [];
    const sub = service.framesFor$('TCS', 'TICK').subscribe((f) => received.push(f));

    hiddenFlag = true;
    fakeDoc.dispatchEvent(new Event('visibilitychange'));
    expect(service.connectionState()).toBe('offline');

    // Stray message while hidden is ignored
    ws1.emitMessage({
      type: 'TICK',
      seq: 1,
      ts: '2026-11-29T03:46:05Z',
      stock: 'TCS',
      ltp: 102,
    });
    expect(received.length).toBe(0);

    // Tab becomes visible -> reconnects immediately
    hiddenFlag = false;
    fakeDoc.dispatchEvent(new Event('visibilitychange'));
    expect(sockets.length).toBe(2);

    const ws2 = sockets[1]!;
    ws2.emitOpen();
    expect(service.connectionState()).toBe('live');
    expect(ws2.parsedSent()).toEqual([
      { type: 'SUBSCRIBE_VIEW', stock: 'TCS', tf: '5m' },
    ]);

    sub.unsubscribe();
  });

  it('triggers reconnect when heartbeat watchdog times out', fakeAsync(() => {
    const ws1 = sockets[0]!;
    ws1.emitOpen();

    tick(5000); // sends PING
    expect(ws1.parsedSent()).toContain({ type: 'PING' });

    tick(1000); // heartbeat timeout expires -> closes socket -> degraded
    expect(service.connectionState()).toBe('degraded');
    expect(ws1.closeCalls.length).toBe(1);
    service.disconnect();
  }));
});
