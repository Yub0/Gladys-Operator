const fs = require('fs');
const WebSocket = require('ws');

const HOST_API_URL = process.env.GLADYS_HOST_API_URL || 'http://127.0.0.1';
const TOKEN = process.env.GLADYS_INTEGRATION_TOKEN || '';
const SELECTOR = process.env.GLADYS_INTEGRATION_SELECTOR || 'fixture';
const MARKER_PATH = '/data/e2e-marker';
const RECONNECT_MIN_MS = 500;
const RECONNECT_MAX_MS = 5000;
const HEARTBEAT_INTERVAL_MS = 10000;

let ws = null;
let heartbeatTimer = null;
let reconnectTimer = null;
let reconnectDelay = RECONNECT_MIN_MS;
let stopping = false;

function log(message) {
  console.log(`${new Date().toISOString()} E2E_FIXTURE ${message}`);
}

function ensureMarker() {
  try {
    const existing = fs.readFileSync(MARKER_PATH, 'utf8').trim();
    log(`DATA existing=${existing}`);
  } catch (e) {
    if (e.code !== 'ENOENT') {
      throw e;
    }
    const created = `${SELECTOR}-${Date.now()}`;
    fs.writeFileSync(MARKER_PATH, created);
    log(`DATA created=${created}`);
  }
}

function websocketUrl(rawUrl) {
  const url = new URL(rawUrl);
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
  url.pathname = '/';
  url.search = '';
  url.hash = '';
  return url.toString();
}

function clearHeartbeat() {
  if (heartbeatTimer) {
    clearInterval(heartbeatTimer);
    heartbeatTimer = null;
  }
}

function send(payload) {
  if (ws && ws.readyState === WebSocket.OPEN) {
    ws.send(JSON.stringify(payload));
  }
}

function scheduleReconnect() {
  if (stopping || reconnectTimer) {
    return;
  }
  const delay = reconnectDelay;
  reconnectDelay = Math.min(reconnectDelay * 2, RECONNECT_MAX_MS);
  log(`RECONNECT delay_ms=${delay}`);
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null;
    connect();
  }, delay);
}

function connect() {
  if (stopping) {
    return;
  }
  const url = websocketUrl(HOST_API_URL);
  log(`CONNECTING url=${url}`);
  ws = new WebSocket(url);

  ws.on('open', () => {
    log('WS_OPEN');
    send({ type: 'authenticate.integration-request', payload: { token: TOKEN } });
  });

  ws.on('message', (raw) => {
    let message;
    try {
      message = JSON.parse(raw.toString());
    } catch (e) {
      log(`INVALID_MESSAGE error=${e.message}`);
      return;
    }
    if (message.type === 'authentication.connected') {
      reconnectDelay = RECONNECT_MIN_MS;
      log(`WS_CONNECTED selector=${SELECTOR}`);
      clearHeartbeat();
      heartbeatTimer = setInterval(() => {
        send({ type: 'external-integration.heartbeat', payload: {} });
      }, HEARTBEAT_INTERVAL_MS);
      return;
    }
    if (message.payload && message.payload.message_id) {
      send({
        type: 'external-integration.command-result',
        payload: { message_id: message.payload.message_id, success: true, data: {} },
      });
    }
  });

  ws.on('close', (code, reason) => {
    clearHeartbeat();
    log(`WS_CLOSED code=${code} reason=${reason.toString()}`);
    scheduleReconnect();
  });

  ws.on('error', (error) => {
    log(`WS_ERROR ${error.message}`);
  });
}

function shutdown(signal) {
  log(`SIGNAL ${signal}`);
  stopping = true;
  clearHeartbeat();
  if (reconnectTimer) {
    clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
  if (ws) {
    try {
      ws.close(1000, 'shutdown');
    } catch (e) {
      log(`CLOSE_ERROR ${e.message}`);
    }
  }
  setTimeout(() => process.exit(0), 100);
}

process.on('SIGTERM', () => shutdown('SIGTERM'));
process.on('SIGINT', () => shutdown('SIGINT'));

ensureMarker();
log(`STARTED selector=${SELECTOR}`);
connect();
