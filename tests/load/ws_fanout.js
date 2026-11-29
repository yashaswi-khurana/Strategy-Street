import ws from 'k6/ws';
import { check } from 'k6';
import { Counter, Trend } from 'k6/metrics';

const BASE_WS_URL = __ENV.WS_URL || 'ws://localhost:8080/ws/market-stream';
const SYMBOL = __ENV.SYMBOL || 'RELIANCE';
const TIMEFRAME = __ENV.TIMEFRAME || '1m';

const wsFrameLatency = new Trend('ws_frame_latency_ms', true);
const wsDroppedFrames = new Counter('ws_dropped_frames');

export const options = {
  vus: 50,
  duration: __ENV.DURATION || '30s',
  thresholds: {
    ws_frame_latency_ms: ['p(95)<50'],
    ws_dropped_frames: ['count==0'],
    checks: ['rate>0.99'],
  },
};

export default function () {
  const res = ws.connect(BASE_WS_URL, {}, function (socket) {
    socket.on('open', function () {
      socket.send(
        JSON.stringify({
          action: 'subscribe',
          symbol: SYMBOL,
          tf: TIMEFRAME,
        }),
      );
    });

    socket.on('message', function (raw) {
      const recvMs = Date.now();
      try {
        const msg = JSON.parse(raw);
        if (msg.type === 'error' && String(msg.code || '').includes('drop')) {
          wsDroppedFrames.add(1);
        }
        if (msg.ts_ms) {
          wsFrameLatency.add(Math.max(0, recvMs - msg.ts_ms));
        }
      } catch (_) {
        // ignore non-JSON heartbeat frames
      }
    });

    socket.setTimeout(function () {
      socket.close();
    }, 25000);
  });

  check(res, {
    'ws handshake 101': (r) => r && r.status === 101,
  });
}
