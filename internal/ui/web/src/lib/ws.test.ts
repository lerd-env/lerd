import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { get } from 'svelte/store';

class MockWebSocket {
  static OPEN = 1;
  static CONNECTING = 0;
  static CLOSED = 3;
  static instances: MockWebSocket[] = [];

  readyState = MockWebSocket.CONNECTING;
  url: string;
  listeners: Record<string, ((e: unknown) => void)[]> = {};
  sent: string[] = [];

  constructor(url: string) {
    this.url = url;
    MockWebSocket.instances.push(this);
  }

  addEventListener(ev: string, fn: (e: unknown) => void) {
    (this.listeners[ev] ||= []).push(fn);
  }

  send(data: string) {
    this.sent.push(data);
  }

  close() {
    this.readyState = MockWebSocket.CLOSED;
    this.fire('close', {});
  }

  fire(ev: string, data: unknown) {
    for (const fn of this.listeners[ev] || []) fn(data);
  }
}

describe('ws client', () => {
  const realWS = globalThis.WebSocket;

  beforeEach(() => {
    MockWebSocket.instances = [];
    // @ts-expect-error test double
    globalThis.WebSocket = MockWebSocket;
    vi.useFakeTimers();
    vi.resetModules();
  });

  afterEach(() => {
    globalThis.WebSocket = realWS;
    vi.useRealTimers();
  });

  it('connects and exposes wsConnected', async () => {
    const { connectWs, wsConnected, disconnectWs } = await import('./ws');
    connectWs();
    expect(MockWebSocket.instances).toHaveLength(1);
    expect(get(wsConnected)).toBe(false);
    MockWebSocket.instances[0].readyState = MockWebSocket.OPEN;
    MockWebSocket.instances[0].fire('open', {});
    expect(get(wsConnected)).toBe(true);
    disconnectWs();
  });

  it('parses message frames into wsMessage', async () => {
    const { connectWs, wsMessage, disconnectWs } = await import('./ws');
    connectWs();
    MockWebSocket.instances[0].fire('message', {
      data: JSON.stringify({ type: 'snapshot', sites: [{ domain: 'a.test' }] })
    });
    const m = get(wsMessage);
    expect(m?.type).toBe('snapshot');
    expect((m?.sites as Array<{ domain: string }>)[0].domain).toBe('a.test');
    disconnectWs();
  });

  it('ignores malformed frames', async () => {
    const { connectWs, wsMessage, disconnectWs } = await import('./ws');
    connectWs();
    MockWebSocket.instances[0].fire('message', { data: 'not-json' });
    expect(get(wsMessage)).toBeNull();
    disconnectWs();
  });

  it('reconnects with backoff after close', async () => {
    const { connectWs, disconnectWs } = await import('./ws');
    connectWs();
    MockWebSocket.instances[0].close();
    expect(MockWebSocket.instances).toHaveLength(1);
    vi.advanceTimersByTime(1000);
    expect(MockWebSocket.instances).toHaveLength(2);
    disconnectWs();
  });
});

describe('ws focus reporting', () => {
  const realWS = globalThis.WebSocket;

  beforeEach(() => {
    MockWebSocket.instances = [];
    // @ts-expect-error test double
    globalThis.WebSocket = MockWebSocket;
    vi.useFakeTimers();
    vi.resetModules();
  });

  afterEach(() => {
    globalThis.WebSocket = realWS;
    vi.useRealTimers();
  });

  it('reports focus on open and on every focus change', async () => {
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(false);
    const { connectWs, disconnectWs } = await import('./ws');
    connectWs();
    const sock = MockWebSocket.instances[0];
    sock.readyState = MockWebSocket.OPEN;
    sock.fire('open', {});
    expect(sock.sent).toContain(JSON.stringify({ type: 'focus', focused: false }));

    window.dispatchEvent(new Event('focus'));
    expect(sock.sent.at(-1)).toBe(JSON.stringify({ type: 'focus', focused: true }));

    window.dispatchEvent(new Event('blur'));
    expect(sock.sent.at(-1)).toBe(JSON.stringify({ type: 'focus', focused: false }));
    disconnectWs();
    hasFocus.mockRestore();
  });

  it('keeps saying so while it holds focus, so the lease does not run out', async () => {
    const { connectWs, disconnectWs } = await import('./ws');
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(true);
    connectWs();
    const sock = MockWebSocket.instances[0];
    sock.readyState = MockWebSocket.OPEN;
    sock.fire('open', {});
    const before = sock.sent.length;

    vi.advanceTimersByTime(25_000);

    const renewals = sock.sent
      .slice(before)
      .filter((m: string) => m === JSON.stringify({ type: 'focus', focused: true }));
    expect(renewals.length).toBeGreaterThan(0);
    hasFocus.mockRestore();
    disconnectWs();
  });

  it('says it is gone on the way out rather than leaving the claim to expire', async () => {
    const { connectWs, disconnectWs } = await import('./ws');
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(true);
    connectWs();
    const sock = MockWebSocket.instances[0];
    sock.readyState = MockWebSocket.OPEN;
    sock.fire('open', {});

    disconnectWs();
    expect(sock.sent).toContain(JSON.stringify({ type: 'focus', focused: false }));
    hasFocus.mockRestore();
  });

  it('tells the server which site the request list shows, again after a reconnect', async () => {
    const { connectWs, watchRequests, disconnectWs } = await import('./ws');
    connectWs();
    const first = MockWebSocket.instances[0];
    first.readyState = MockWebSocket.OPEN;
    first.fire('open', {});
    const other = watchRequests('acme.test', 'feature');
    const unwatch = watchRequests('acme.test', 'feature');
    const watching = JSON.stringify({ type: 'requests', domain: 'acme.test', branch: 'feature', instance: '' });
    expect(first.sent).toContain(watching);

    first.fire('close', {});
    vi.advanceTimersByTime(1000);
    const second = MockWebSocket.instances[1];
    second.readyState = MockWebSocket.OPEN;
    second.fire('open', {});
    expect(second.sent).toContain(watching);

    // A second list on the same site going away leaves the first one watched.
    unwatch();
    expect(second.sent.at(-1)).toBe(watching);
    other();
    expect(second.sent.at(-1)).toBe(JSON.stringify({ type: 'requests', domain: '', branch: '', instance: '' }));
    disconnectWs();
  });
});
