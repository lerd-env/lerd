import { writable } from 'svelte/store';
import { wsUrl } from './api';

// NotificationEvent is the kind-agnostic shape every push or WS-delivered
// notification carries. Mirrors push.Notification in the Go backend. The SW
// uses title/body directly (English fallback); the page resolves title_key
// / body_key via Paraglide with params.
export interface NotificationEvent {
  kind: string;
  title?: string;
  title_key?: string;
  body?: string;
  body_key?: string;
  params?: Record<string, string>;
  tag?: string;
  url?: string;
  icon?: string;
  data?: Record<string, string>;
  // Set when lerd-ui stored the event in the bell's history.
  history_id?: number;
  at?: number;
}

export interface WsMessage {
  type: string;
  sites?: unknown;
  services?: unknown;
  status?: unknown;
  unhealthy_workers?: unknown;
  dumps_status?: unknown;
  devtools_status?: unknown;
  profiler_status?: unknown;
  notification?: NotificationEvent;
  // The theme the config now holds, sent when another device switched it. A
  // message typed theme_list carries nothing and means the themes on offer
  // changed, which is what a desktop theme swap looks like from here.
  theme?: string;
  // A requests frame names the site whose request list has something new.
  domain?: string;
  branch?: string;
  instance?: string;
}

export const wsConnected = writable<boolean>(false);
export const wsMessage = writable<WsMessage | null>(null);

let socket: WebSocket | null = null;
let backoff = 1000;
let reconnectTimer: ReturnType<typeof setTimeout> | null = null;

// The server routes notifications to the page instead of the desktop while a
// dashboard window has focus, so it needs the window's focus state, not just the
// tab visibility the poll cadence runs on. A hidden tab is never focused.
function windowFocused(): boolean {
  if (typeof document === 'undefined') return false;
  return !document.hidden && document.hasFocus();
}

let lastFocus: boolean | null = null;

// The server holds focus as a short lease rather than a flag, so a window that
// goes away stops suppressing desktop notifications within seconds instead of
// keeping them silenced until its socket is reaped. This is how often the
// window that has focus says so again.
const focusRenewMs = 10_000;
let focusRenewTimer: ReturnType<typeof setInterval> | null = null;

function sendFocus(focused: boolean, renewal = false) {
  if (!socket || socket.readyState !== WebSocket.OPEN) return;
  if (!renewal && focused === lastFocus) return;
  try {
    socket.send(JSON.stringify({ type: 'focus', focused }));
    lastFocus = focused;
  } catch {
    /* non-fatal */
  }
}

function watchFocus() {
  if (focusWatched || typeof window === 'undefined') return;
  focusWatched = true;
  // The events are the source of truth once they start arriving: hasFocus() is
  // only consulted for the state we start from and when a tab is revealed.
  window.addEventListener('focus', () => sendFocus(true));
  window.addEventListener('blur', () => sendFocus(false));
  document.addEventListener('visibilitychange', () => sendFocus(windowFocused()));
  // Renew while this window still has focus. Nothing is sent otherwise: a
  // lease nobody renews runs out, which is what releases a window that was
  // closed, suspended or navigated away from without saying so.
  focusRenewTimer = setInterval(() => {
    if (windowFocused()) sendFocus(true, true);
  }, focusRenewMs);
}

let focusWatched = false;

// The request lists on screen, newest last. Each names the site it shows, and
// the socket follows the newest, so one list going away leaves the others
// watched. Kept so a reconnect asks again.
const requestWatchers: { domain: string; branch: string; instance: string }[] = [];

function sendRequestsWatch() {
  if (!socket || socket.readyState !== WebSocket.OPEN) return;
  const want = requestWatchers.at(-1) ?? { domain: '', branch: '', instance: '' };
  try {
    socket.send(JSON.stringify({ type: 'requests', ...want }));
  } catch {
    /* non-fatal */
  }
}

// watchRequests asks the server to say when a site gets a new request, until
// the returned function is called. The server follows one site per socket.
export function watchRequests(domain: string, branch: string, instance = ''): () => void {
  const w = { domain, branch, instance };
  requestWatchers.push(w);
  sendRequestsWatch();
  return () => {
    const i = requestWatchers.indexOf(w);
    if (i < 0) return;
    requestWatchers.splice(i, 1);
    sendRequestsWatch();
  };
}

export function connectWs() {
  if (socket && (socket.readyState === WebSocket.OPEN || socket.readyState === WebSocket.CONNECTING)) {
    return;
  }
  try {
    const ws = new WebSocket(wsUrl('/api/ws'));
    socket = ws;
    ws.addEventListener('open', () => {
      backoff = 1000;
      wsConnected.set(true);
      try {
        ws.send(JSON.stringify({ type: 'visibility', visible: !document.hidden }));
      } catch {
        /* non-fatal */
      }
      watchFocus();
      lastFocus = null;
      sendFocus(windowFocused());
      if (requestWatchers.length) sendRequestsWatch();
    });
    ws.addEventListener('message', (e) => {
      try {
        const msg = JSON.parse(e.data) as WsMessage;
        wsMessage.set(msg);
      } catch {
        /* ignore bad frames */
      }
    });
    ws.addEventListener('close', () => {
      socket = null;
      lastFocus = null;
      wsConnected.set(false);
      const delay = Math.min(30000, backoff);
      backoff = Math.min(30000, backoff * 2);
      reconnectTimer = setTimeout(connectWs, delay);
    });
    ws.addEventListener('error', () => {
      /* onclose fires next and handles reconnect */
    });
  } catch {
    reconnectTimer = setTimeout(connectWs, 1000);
  }
}

export function disconnectWs() {
  if (reconnectTimer) {
    clearTimeout(reconnectTimer);
    reconnectTimer = null;
  }
  // Tell the server on the way out. The lease covers the case where this
  // never lands, a crashed tab or a killed browser, but saying so is instant
  // and the page is usually still able to.
  sendFocus(false);
  if (socket) {
    socket.close();
    socket = null;
  }
  lastFocus = null;
}
