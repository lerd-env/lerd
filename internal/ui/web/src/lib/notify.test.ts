import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest';
import { get } from 'svelte/store';

// Mock dashboard store so tests don't pull in services/site fetching.
const openOverlay = vi.fn();
vi.mock('$stores/dashboard', () => ({
  openOverlayUrl: (url: string) => openOverlay(url)
}));

// MockNotification stands in for the global Notification constructor.
class MockNotification {
  static permission: NotificationPermission = 'granted';
  static instances: MockNotification[] = [];
  static requestPermission = vi.fn(async () => MockNotification.permission);
  title: string;
  body?: string;
  tag?: string;
  constructor(title: string, opts?: NotificationOptions) {
    this.title = title;
    this.body = opts?.body;
    this.tag = opts?.tag;
    MockNotification.instances.push(this);
  }
  close() {
    /* noop */
  }
  onclick: (() => void) | null = null;
}

const swShows: Array<{ title: string; opts?: NotificationOptions }> = [];
const delivered: Array<{ close: () => void }> = [];

function installSWMock() {
  const reg = {
    showNotification: vi.fn(async (title: string, opts?: NotificationOptions) => {
      swShows.push({ title, opts });
    }),
    getNotifications: vi.fn(async () => delivered)
  };
  Object.defineProperty(globalThis.navigator, 'serviceWorker', {
    configurable: true,
    value: {
      ready: Promise.resolve(reg),
      addEventListener: vi.fn()
    }
  });
}
function removeSWMock() {
  delete (globalThis.navigator as unknown as { serviceWorker?: unknown }).serviceWorker;
}

interface Notification {
  kind: string;
  title?: string;
  title_key?: string;
  body?: string;
  body_key?: string;
  params?: Record<string, string>;
  tag?: string;
  url?: string;
  data?: Record<string, string>;
}

describe('notify dispatcher', () => {
  // These run as a window in the background, the case that raises a desktop
  // popup. jsdom 31 reports every document as focused unless told otherwise.
  let unfocused: { mockRestore(): void };
  beforeEach(async () => {
    unfocused = vi.spyOn(document, 'hasFocus').mockReturnValue(false);
    MockNotification.instances = [];
    MockNotification.permission = 'granted';
    swShows.length = 0;
    openOverlay.mockClear();
    // @ts-expect-error test double
    globalThis.Notification = MockNotification;
    localStorage.clear();
    installSWMock();
    vi.resetModules();
    // Most tests run on a page that already knows it delivers to the browser.
    (await import('./notify')).notifyDelivery.set('browser');
  });

  afterEach(() => {
    unfocused.mockRestore();
    // @ts-expect-error reset
    delete globalThis.Notification;
    removeSWMock();
  });

  it('fires a notification via SW.showNotification when a WS notification arrives', async () => {
    const { initNotify } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    const evt: Notification = {
      kind: 'mail',
      title: 'New email: Welcome',
      body: 'From: alice@x.com',
      tag: 'lerd-mail-abc',
      url: '#service/mailpit/view/abc',
      data: { id: 'abc' }
    };
    wsMessage.set({ type: 'notification', notification: evt });
    await Promise.resolve();
    await Promise.resolve();

    expect(swShows).toHaveLength(1);
    expect(swShows[0].title).toBe('New email: Welcome');
    expect(swShows[0].opts?.body).toBe('From: alice@x.com');
    expect(swShows[0].opts?.tag).toBe('lerd-mail-abc');
    expect((swShows[0].opts?.data as { kind?: string })?.kind).toBe('mail');
  });

  // Notifications left on the desktop count as unread in the launcher badge
  // (Plasma, the PWA's dock icon), so seeing the dashboard retires them.
  it('closes delivered notifications and clears the app badge when the window gains focus', async () => {
    const closes = [vi.fn(), vi.fn()];
    delivered.push(...closes.map((close) => ({ close })));
    const clearAppBadge = vi.fn(async () => {});
    Object.defineProperty(globalThis.navigator, 'clearAppBadge', { configurable: true, value: clearAppBadge });
    const { initNotify } = await import('./notify');

    initNotify();
    window.dispatchEvent(new Event('focus'));
    await vi.waitFor(() => {
      for (const close of closes) expect(close).toHaveBeenCalled();
    });
    expect(clearAppBadge).toHaveBeenCalled();
    delivered.length = 0;
    delete (globalThis.navigator as unknown as { clearAppBadge?: unknown }).clearAppBadge;
  });

  // Launching the app or reloading it in front fires no focus event, and that
  // is the commonest way to open it.
  it('retires delivered notifications at startup when the window already has focus', async () => {
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(true);
    const close = vi.fn();
    delivered.push({ close });
    const clearAppBadge = vi.fn(async () => {});
    Object.defineProperty(globalThis.navigator, 'clearAppBadge', { configurable: true, value: clearAppBadge });
    const { initNotify } = await import('./notify');

    initNotify();
    await vi.waitFor(() => expect(close).toHaveBeenCalled());
    expect(clearAppBadge).toHaveBeenCalled();
    delivered.length = 0;
    delete (globalThis.navigator as unknown as { clearAppBadge?: unknown }).clearAppBadge;
    hasFocus.mockRestore();
  });

  it('closes page-level fallback popups when the window gains focus', async () => {
    removeSWMock();
    const close = vi.spyOn(MockNotification.prototype, 'close');
    const { initNotify } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    wsMessage.set({ type: 'notification', notification: { kind: 'mail', title: 'fallback' } });
    await vi.waitFor(() => expect(MockNotification.instances).toHaveLength(1));
    window.dispatchEvent(new Event('focus'));
    await vi.waitFor(() => expect(close).toHaveBeenCalled());
    close.mockRestore();
  });

  // The desktop app can load before lerd-ui answers. Guessing "browser" then
  // put a page popup beside every native one, and Plasma badged the app with them.
  it('raises no desktop popup while the sink is still unknown', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockRejectedValue(new Error('lerd-ui is down'));
    const { initNotify, notificationHistory, notifyDelivery } = await import('./notify');
    const { wsMessage } = await import('./ws');
    notifyDelivery.set(null);

    initNotify();
    await Promise.resolve();
    wsMessage.set({ type: 'notification', notification: { kind: 'mail', title: 'while unknown' } });
    await Promise.resolve();
    await Promise.resolve();

    expect(swShows).toHaveLength(0);
    expect(get(notificationHistory)).toHaveLength(1);
    fetchSpy.mockRestore();
  });

  it('asks for the sink again when the websocket reconnects', async () => {
    const fetchSpy = vi
      .spyOn(globalThis, 'fetch')
      .mockRejectedValueOnce(new Error('lerd-ui is down'))
      .mockResolvedValue(new Response(JSON.stringify({ target: 'native' }), { status: 200 }));
    const { initNotify, notifyDelivery } = await import('./notify');
    const { wsConnected } = await import('./ws');

    initNotify();
    wsConnected.set(true);
    await vi.waitFor(() => expect(get(notifyDelivery)).toBe('native'));
    fetchSpy.mockRestore();
  });

  // A desktop app connecting can move an unset sink to native under a page that
  // already loaded; the page has to follow, or it doubles the app's popups.
  it('asks for the sink again when lerd says it may have changed', async () => {
    const fetchSpy = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValueOnce(new Response(JSON.stringify({ target: 'browser' }), { status: 200 }))
      .mockResolvedValue(new Response(JSON.stringify({ target: 'native' }), { status: 200 }));
    const { initNotify, notifyDelivery } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    await vi.waitFor(() => expect(get(notifyDelivery)).toBe('browser'));
    wsMessage.set({ type: 'notify_target' });
    await vi.waitFor(() => expect(get(notifyDelivery)).toBe('native'));
    fetchSpy.mockRestore();
  });

  it('raises nothing on the desktop while the dashboard window has focus', async () => {
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(true);
    const { initNotify } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    wsMessage.set({
      type: 'notification',
      notification: { kind: 'mail', title: 'already on screen' }
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(swShows).toHaveLength(0);
    hasFocus.mockRestore();
  });

  // With the native sink the daemon posts its own desktop popup, so a page
  // raising a second one duplicates it and steals the click from the desktop
  // app (#1042). The bell still records the event.
  it('leaves the desktop to the daemon when delivery is native', async () => {
    const { initNotify, notifyDelivery, notificationHistory } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    notifyDelivery.set('native');
    wsMessage.set({
      type: 'notification',
      notification: { kind: 'mail', title: 'New email: Welcome' }
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(swShows).toHaveLength(0);
    expect(MockNotification.instances).toHaveLength(0);
    expect(get(notificationHistory)).toHaveLength(1);
  });

  // Under the native sink the browser prefs have no UI, so they must not gate
  // the bell: a kind the browser prefs default off (or the user turned off
  // before switching to native) still reaches the notification centre when the
  // daemon delivers it natively (#968 regression).
  it('records to the bell under the native sink even when browser prefs are off', async () => {
    const { initNotify, notifyDelivery, notifyNativeKinds, setNotifyPref, notificationHistory } =
      await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    notifyDelivery.set('native');
    notifyNativeKinds.set({ mail: true });
    setNotifyPref('mail', false); // browser pref off, unreachable in native mode

    wsMessage.set({
      type: 'notification',
      notification: { kind: 'mail', title: 'New email: Welcome' }
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(get(notificationHistory)).toHaveLength(1);
  });

  it('drops a kind the daemon suppresses natively', async () => {
    const { initNotify, notifyDelivery, notifyNativeKinds, notificationHistory } =
      await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    notifyDelivery.set('native');
    notifyNativeKinds.set({ dump: false });

    wsMessage.set({
      type: 'notification',
      notification: { kind: 'dump', title: 'ray()' }
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(get(notificationHistory)).toHaveLength(0);
  });

  it('still raises it on the desktop under the browser sink', async () => {
    const { initNotify, notifyDelivery } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    notifyDelivery.set('browser');
    wsMessage.set({
      type: 'notification',
      notification: { kind: 'mail', title: 'New email: Welcome' }
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(swShows).toHaveLength(1);
  });

  it('suppresses notifications for kinds the user has disabled', async () => {
    const { initNotify, setNotifyPref } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    setNotifyPref('mail', false);

    wsMessage.set({
      type: 'notification',
      notification: { kind: 'mail', title: 'should not fire' }
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(swShows).toHaveLength(0);
  });

  it('suppresses notifications when the master toggle is off', async () => {
    const { initNotify, setNotifyMaster } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    setNotifyMaster(false);

    wsMessage.set({
      type: 'notification',
      notification: { kind: 'mail', title: 'masked' }
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(swShows).toHaveLength(0);
  });

  it('fires N+1 notifications by default and suppresses them once toggled off', async () => {
    const { initNotify, setNotifyPref } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    // nplusone defaults on, so the first warning fires.
    wsMessage.set({
      type: 'notification',
      notification: { kind: 'nplusone', title: 'N+1 on acme', tag: 'lerd-nplusone-a' }
    });
    await Promise.resolve();
    await Promise.resolve();
    expect(swShows).toHaveLength(1);

    // Turning the category off suppresses subsequent N+1 warnings.
    setNotifyPref('nplusone', false);
    wsMessage.set({
      type: 'notification',
      notification: { kind: 'nplusone', title: 'N+1 on beta', tag: 'lerd-nplusone-b' }
    });
    await Promise.resolve();
    await Promise.resolve();
    expect(swShows).toHaveLength(1);
  });

  it('deduplicates back-to-back notifications with the same tag', async () => {
    const { initNotify } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    const evt: Notification = { kind: 'mail', title: 'x', tag: 'lerd-mail-dup' };
    wsMessage.set({ type: 'notification', notification: evt });
    wsMessage.set({ type: 'notification', notification: { ...evt } });
    await Promise.resolve();
    await Promise.resolve();

    expect(swShows).toHaveLength(1);
  });

  it('allows a same-tag notification once the dedupe window has passed', async () => {
    vi.useFakeTimers();
    try {
      vi.setSystemTime(new Date('2026-05-18T10:00:00Z'));
      const { initNotify } = await import('./notify');
      const { wsMessage } = await import('./ws');

      initNotify();
      const evt: Notification = { kind: 'mail', title: 'first', tag: 'lerd-test' };
      wsMessage.set({ type: 'notification', notification: evt });
      await Promise.resolve();
      await Promise.resolve();

      vi.setSystemTime(new Date('2026-05-18T10:00:05Z'));
      wsMessage.set({
        type: 'notification',
        notification: { ...evt, title: 'second' }
      });
      await Promise.resolve();
      await Promise.resolve();

      expect(swShows).toHaveLength(2);
    } finally {
      vi.useRealTimers();
    }
  });

  it('does not dedupe across kinds even with the same tag', async () => {
    const { initNotify } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    wsMessage.set({
      type: 'notification',
      notification: { kind: 'mail', title: 'M', tag: 'shared' }
    });
    wsMessage.set({
      type: 'notification',
      notification: { kind: 'worker_failed', title: 'W', tag: 'shared' }
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(swShows).toHaveLength(2);
  });

  it('persists and exposes preferences', async () => {
    const { setNotifyPref, setNotifyMaster, notifyPrefs } = await import('./notify');

    setNotifyPref('dump', true);
    setNotifyMaster(false);

    const cur = get(notifyPrefs);
    expect(cur.kinds.dump).toBe(true);
    expect(cur.enabled).toBe(false);

    const stored = localStorage.getItem('lerd:notify:prefs');
    expect(stored).toBeTruthy();
    const parsed = JSON.parse(stored!);
    expect(parsed.kinds.dump).toBe(true);
    expect(parsed.enabled).toBe(false);
  });

  it('default prefs enable mail/worker/op/update and disable dump', async () => {
    const { notifyPrefs } = await import('./notify');
    const cur = get(notifyPrefs);
    expect(cur.enabled).toBe(true);
    expect(cur.kinds.mail).toBe(true);
    expect(cur.kinds.worker_failed).toBe(true);
    expect(cur.kinds.op_done).toBe(true);
    expect(cur.kinds.update_available).toBe(true);
    expect(cur.kinds.dump).toBe(false);
  });
});

describe('forgetCurrentBrowser', () => {
  interface FakeSub {
    endpoint: string;
    unsubscribe: ReturnType<typeof vi.fn>;
  }
  let fakeSub: FakeSub | null = null;
  let subscribeMock: ReturnType<typeof vi.fn>;

  function installPushMock(endpoint: string | null) {
    fakeSub = endpoint
      ? { endpoint, unsubscribe: vi.fn(async () => true) }
      : null;
    subscribeMock = vi.fn(async () => ({
      endpoint: 'https://push.example/new',
      toJSON: () => ({
        endpoint: 'https://push.example/new',
        keys: { p256dh: 'p', auth: 'a' }
      })
    }));
    const reg = {
      showNotification: vi.fn(),
      pushManager: {
        getSubscription: vi.fn(async () => fakeSub),
        subscribe: subscribeMock
      }
    };
    Object.defineProperty(globalThis.navigator, 'serviceWorker', {
      configurable: true,
      value: { ready: Promise.resolve(reg), addEventListener: vi.fn() }
    });
    // PushManager presence is the gate ensurePushSubscription checks.
    (globalThis as unknown as { PushManager?: object }).PushManager = function PushManager() {};
  }

  beforeEach(() => {
    MockNotification.permission = 'granted';
    // @ts-expect-error test double
    globalThis.Notification = MockNotification;
    localStorage.clear();
    vi.resetModules();
  });

  afterEach(() => {
    // @ts-expect-error reset
    delete globalThis.Notification;
    delete (globalThis as unknown as { PushManager?: object }).PushManager;
    delete (globalThis.navigator as unknown as { serviceWorker?: unknown }).serviceWorker;
  });

  it('unsubscribes and sets the flag when endpoint matches the current sub', async () => {
    installPushMock('https://push.example/mine');
    const { forgetCurrentBrowser, autoSubscribeDisabled } = await import('./notify');

    const result = await forgetCurrentBrowser('https://push.example/mine');

    expect(result).toBe(true);
    expect(fakeSub?.unsubscribe).toHaveBeenCalledTimes(1);
    expect(localStorage.getItem('lerd:notify:auto-subscribe')).toBe('0');
    expect(get(autoSubscribeDisabled)).toBe(true);
  });

  it('is a no-op when endpoint does not match', async () => {
    installPushMock('https://push.example/mine');
    const { forgetCurrentBrowser, autoSubscribeDisabled } = await import('./notify');

    const result = await forgetCurrentBrowser('https://push.example/somebody-else');

    expect(result).toBe(false);
    expect(fakeSub?.unsubscribe).not.toHaveBeenCalled();
    expect(localStorage.getItem('lerd:notify:auto-subscribe')).toBeNull();
    expect(get(autoSubscribeDisabled)).toBe(false);
  });

  it('is a no-op when the browser has no subscription', async () => {
    installPushMock(null);
    const { forgetCurrentBrowser, autoSubscribeDisabled } = await import('./notify');

    const result = await forgetCurrentBrowser('https://push.example/anything');

    expect(result).toBe(false);
    expect(get(autoSubscribeDisabled)).toBe(false);
  });

  it('initNotify skips ensurePushSubscription when the flag is set', async () => {
    installPushMock('https://push.example/mine');
    localStorage.setItem('lerd:notify:auto-subscribe', '0');

    const reg = await navigator.serviceWorker!.ready;
    const getSub = (reg as unknown as { pushManager: { getSubscription: ReturnType<typeof vi.fn> } })
      .pushManager.getSubscription;

    const { initNotify } = await import('./notify');
    initNotify();
    await Promise.resolve();
    await Promise.resolve();

    expect(getSub).not.toHaveBeenCalled();
  });

  it('enableNotifications clears the flag and triggers a re-subscribe', async () => {
    installPushMock(null);
    localStorage.setItem('lerd:notify:auto-subscribe', '0');

    const { enableNotifications, autoSubscribeDisabled } = await import('./notify');
    // apiFetch will try to hit /api/push/vapid-public-key — stub fetch so
    // ensurePushSubscription's branch returns silently instead of throwing.
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(null, { status: 404 })
    );

    const res = await enableNotifications();
    await Promise.resolve();

    expect(res).toBe('granted');
    expect(localStorage.getItem('lerd:notify:auto-subscribe')).toBeNull();
    expect(get(autoSubscribeDisabled)).toBe(false);

    fetchSpy.mockRestore();
  });
});

describe('detectBrowserFamily', () => {
  it('classifies Chrome as chromium', async () => {
    const { detectBrowserFamily } = await import('./notify');
    expect(
      detectBrowserFamily(
        'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36'
      )
    ).toBe('chromium');
  });

  it('classifies Edge as chromium', async () => {
    const { detectBrowserFamily } = await import('./notify');
    expect(
      detectBrowserFamily(
        'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36 Edg/130.0.0.0'
      )
    ).toBe('chromium');
  });

  it('classifies Opera as chromium', async () => {
    const { detectBrowserFamily } = await import('./notify');
    expect(
      detectBrowserFamily(
        'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36 OPR/115.0.0.0'
      )
    ).toBe('chromium');
  });

  it('classifies Firefox as firefox', async () => {
    const { detectBrowserFamily } = await import('./notify');
    expect(
      detectBrowserFamily(
        'Mozilla/5.0 (X11; Linux x86_64; rv:130.0) Gecko/20100101 Firefox/130.0'
      )
    ).toBe('firefox');
  });

  it('classifies Safari (without Chrome) as safari', async () => {
    const { detectBrowserFamily } = await import('./notify');
    expect(
      detectBrowserFamily(
        'Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15'
      )
    ).toBe('safari');
  });

  it('falls back to other for empty or unknown UAs', async () => {
    const { detectBrowserFamily } = await import('./notify');
    expect(detectBrowserFamily('')).toBe('other');
    expect(detectBrowserFamily('SomeCustomBot/1.0')).toBe('other');
  });
});

describe('in-app notifications', () => {
  beforeEach(async () => {
    MockNotification.instances = [];
    MockNotification.permission = 'granted';
    swShows.length = 0;
    // @ts-expect-error test double
    globalThis.Notification = MockNotification;
    localStorage.clear();
    installSWMock();
    vi.resetModules();
    (await import('./notify')).notifyDelivery.set('browser');
  });

  afterEach(() => {
    // @ts-expect-error reset
    delete globalThis.Notification;
    removeSWMock();
  });

  it('shows the event in the page while the window has focus', async () => {
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(true);
    const { initNotify, inAppNotifications, dismissInApp } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    wsMessage.set({
      type: 'notification',
      notification: { kind: 'mail', title: 'New email', body: 'From alice' }
    });
    await Promise.resolve();
    await Promise.resolve();

    const list = get(inAppNotifications);
    expect(list).toHaveLength(1);
    expect(list[0].title).toBe('New email');
    expect(list[0].failed).toBe(false);
    expect(swShows).toHaveLength(0);

    dismissInApp(list[0].id);
    expect(get(inAppNotifications)).toHaveLength(0);
    hasFocus.mockRestore();
  });

  it('records a failure in the page even when the desktop popup also fires', async () => {
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(false);
    const { initNotify, inAppNotifications } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    wsMessage.set({
      type: 'notification',
      notification: { kind: 'op_failed', title: 'Migrate failed: mariadb', body: 'exit 127' }
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(get(inAppNotifications)[0].failed).toBe(true);
    expect(swShows).toHaveLength(1);
    hasFocus.mockRestore();
  });

  it('leaves a downed worker to the health banner instead of a toast', async () => {
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(true);
    const { initNotify, inAppNotifications, notificationHistory } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    wsMessage.set({
      type: 'notification',
      notification: { kind: 'worker_failed', title: 'Worker failed', body: 'queue on acme' }
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(get(inAppNotifications)).toHaveLength(0);
    expect(get(notificationHistory)[0].kind).toBe('worker_failed');
    hasFocus.mockRestore();
  });

  it('still shows a downed worker on the desktop when the window is away', async () => {
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(false);
    const { initNotify } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    wsMessage.set({
      type: 'notification',
      notification: { kind: 'worker_failed', title: 'Worker failed', body: 'queue on acme' }
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(swShows).toHaveLength(1);
    hasFocus.mockRestore();
  });

  it('reports a failure even with notifications muted', async () => {
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(true);
    const { initNotify, setNotifyMaster, inAppNotifications } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    setNotifyMaster(false);
    wsMessage.set({
      type: 'notification',
      notification: { kind: 'op_failed', title: 'Install failed: PHP 8.5', body: 'boom' }
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(get(inAppNotifications)).toHaveLength(1);
    hasFocus.mockRestore();
  });
});

describe('notification centre', () => {
  beforeEach(() => {
    MockNotification.instances = [];
    MockNotification.permission = 'granted';
    swShows.length = 0;
    // @ts-expect-error test double
    globalThis.Notification = MockNotification;
    localStorage.clear();
    installSWMock();
    vi.resetModules();
  });

  afterEach(() => {
    // @ts-expect-error reset
    delete globalThis.Notification;
    removeSWMock();
  });

  it('keeps every delivered notification, unread, and survives a reload', async () => {
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(false);
    const first = await import('./notify');
    const { wsMessage } = await import('./ws');

    first.initNotify();
    wsMessage.set({
      type: 'notification',
      notification: { kind: 'op_failed', title: 'Migrate failed: mariadb', body: 'exit 127' }
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(get(first.unreadNotifications)).toBe(1);

    // A reload re-reads the persisted list rather than starting empty.
    vi.resetModules();
    const reloaded = await import('./notify');
    expect(get(reloaded.notificationHistory)).toHaveLength(1);
    expect(get(reloaded.unreadNotifications)).toBe(1);

    reloaded.markNotificationsRead();
    expect(get(reloaded.unreadNotifications)).toBe(0);

    reloaded.clearNotificationHistory();
    expect(get(reloaded.notificationHistory)).toHaveLength(0);
    hasFocus.mockRestore();
  });
});

describe('test notification', () => {
  beforeEach(() => {
    MockNotification.instances = [];
    MockNotification.permission = 'granted';
    swShows.length = 0;
    // @ts-expect-error test double
    globalThis.Notification = MockNotification;
    localStorage.clear();
    installSWMock();
    vi.resetModules();
  });

  afterEach(() => {
    // @ts-expect-error reset
    delete globalThis.Notification;
    removeSWMock();
  });

  // Send test is pressed from the settings panel, so the window always has
  // focus; suppressing it there would make the button look broken.
  it('reaches the desktop even with the dashboard focused, and is not filed in the centre', async () => {
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(true);
    const { initNotify, notificationHistory, inAppNotifications } = await import('./notify');
    const { wsMessage } = await import('./ws');

    initNotify();
    wsMessage.set({
      type: 'notification',
      notification: { kind: 'test', title: 'lerd notifications test' }
    });
    await Promise.resolve();
    await Promise.resolve();

    expect(swShows).toHaveLength(1);
    expect(get(notificationHistory)).toHaveLength(0);
    expect(get(inAppNotifications)).toHaveLength(0);
    hasFocus.mockRestore();
  });
});

describe('notification ids', () => {
  beforeEach(() => {
    MockNotification.instances = [];
    MockNotification.permission = 'granted';
    swShows.length = 0;
    // @ts-expect-error test double
    globalThis.Notification = MockNotification;
    localStorage.clear();
    installSWMock();
    vi.resetModules();
  });

  afterEach(() => {
    // @ts-expect-error reset
    delete globalThis.Notification;
    removeSWMock();
  });

  // A repeated id makes the keyed list throw each_key_duplicate, which takes
  // the whole dashboard down, so ids have to outlive the page that made them.
  // The stored list is renumbered on load for the same reason: a payload
  // written by an older build can already carry repeats.
  it('stay unique across a reload', async () => {
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(false);
    const first = await import('./notify');
    const { wsMessage } = await import('./ws');
    first.initNotify();
    wsMessage.set({ type: 'notification', notification: { kind: 'op_done', title: 'one' } });
    await Promise.resolve();
    await Promise.resolve();

    vi.resetModules();
    const reloaded = await import('./notify');
    const ws2 = await import('./ws');
    reloaded.initNotify();
    ws2.wsMessage.set({ type: 'notification', notification: { kind: 'op_done', title: 'two' } });
    await Promise.resolve();
    await Promise.resolve();

    const ids = get(reloaded.notificationHistory).map((r) => r.id);
    expect(ids).toHaveLength(2);
    expect(new Set(ids).size).toBe(2);
    hasFocus.mockRestore();
  });
});

describe('stored notification history', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.resetModules();
  });

  it('renumbers a stored list that repeats an id', async () => {
    localStorage.setItem(
      'lerd:notify:history',
      JSON.stringify([
        { id: 1, kind: 'op_failed', title: 'Migrate failed', body: '', url: '', failed: true, at: 1, read: false },
        { id: 1, kind: 'op_done', title: 'Update finished', body: '', url: '', failed: false, at: 2, read: true }
      ])
    );

    const { notificationHistory } = await import('./notify');
    const ids = get(notificationHistory).map((r) => r.id);
    expect(ids).toHaveLength(2);
    expect(new Set(ids).size).toBe(2);
  });

  it('drops junk rather than rendering it', async () => {
    localStorage.setItem('lerd:notify:history', JSON.stringify([null, 7, { id: 3 }]));
    const { notificationHistory } = await import('./notify');
    expect(get(notificationHistory)).toHaveLength(0);
  });

  // Entries written before debug notifications learned to open the site they
  // came from still point at the global bridge view, and the list outlives the
  // build that wrote it, so the stale route is rewritten on load (#1005).
  it('retargets a stored debug notification away from the bridge view', async () => {
    localStorage.setItem(
      'lerd:notify:history',
      JSON.stringify([
        { id: 1, kind: 'nplusone', title: 'Possible N+1 query on acme', body: '', url: '#system/dump-bridge', failed: false, at: 1, read: false },
        { id: 2, kind: 'op_done', title: 'Update finished', body: '', url: '#services/mysql', failed: false, at: 2, read: true }
      ])
    );

    const { notificationHistory } = await import('./notify');
    const urls = get(notificationHistory).map((r) => r.url);
    expect(urls).toEqual(['#sites', '#services/mysql']);
  });
});

describe('notification severity', () => {
  it('reads a detected problem as a warning, not a completed action', async () => {
    const { notificationSeverity } = await import('./notify');
    expect(notificationSeverity('nplusone', false)).toBe('warning');
    expect(notificationSeverity('slow_route', false)).toBe('warning');
    expect(notificationSeverity('op_done', false)).toBe('info');
    expect(notificationSeverity('mail', false)).toBe('info');
    expect(notificationSeverity('op_failed', true)).toBe('failure');
    // A failed operation outranks its category.
    expect(notificationSeverity('nplusone', true)).toBe('failure');
  });
});

describe('notifyLocalFailure', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.resetModules();
  });

  it('puts a page-detected failure on the in-app surface and in the history', async () => {
    const { notifyLocalFailure, inAppNotifications, notificationHistory } = await import('./notify');

    notifyLocalFailure('php_ini', 'PHP-FPM restart failed for PHP 8.4', 'unit did not come back');

    const inApp = get(inAppNotifications);
    expect(inApp).toHaveLength(1);
    expect(inApp[0].title).toBe('PHP-FPM restart failed for PHP 8.4');
    expect(inApp[0].body).toBe('unit did not come back');
    // failed entries are the ones NotificationToasts refuses to auto-dismiss.
    expect(inApp[0].failed).toBe(true);

    expect(get(notificationHistory)[0].title).toBe('PHP-FPM restart failed for PHP 8.4');
  });

  it('does not depend on the window having focus, unlike pushed events', async () => {
    const hasFocus = vi.spyOn(document, 'hasFocus').mockReturnValue(false);
    const { notifyLocalFailure, inAppNotifications } = await import('./notify');

    notifyLocalFailure('php_ini', 'title', 'body');

    expect(get(inAppNotifications)).toHaveLength(1);
    hasFocus.mockRestore();
  });
});

describe('notifyLocalInfo', () => {
  beforeEach(() => {
    localStorage.clear();
    vi.resetModules();
  });

  // The outcome of a click the user just made is worth a toast and nothing
  // more; keeping it out of the centre is what stops the bell filling up with
  // echoes of the user's own actions.
  it('toasts the result without recording it in the centre', async () => {
    const { notifyLocalInfo, inAppNotifications, notificationHistory } = await import('./notify');

    notifyLocalInfo('update_check', 'PHP 8.4', 'Base image is current');

    const inApp = get(inAppNotifications);
    expect(inApp).toHaveLength(1);
    expect(inApp[0].body).toBe('Base image is current');
    // Not a failure, so NotificationToasts auto-dismisses it.
    expect(inApp[0].failed).toBe(false);

    expect(get(notificationHistory)).toHaveLength(0);
  });
});

describe('app badge', () => {
  let setAppBadge: ReturnType<typeof vi.fn>;
  let clearAppBadge: ReturnType<typeof vi.fn>;
  beforeEach(() => {
    localStorage.clear();
    vi.resetModules();
    setAppBadge = vi.fn(async () => {});
    clearAppBadge = vi.fn(async () => {});
    Object.defineProperty(globalThis.navigator, 'setAppBadge', { configurable: true, value: setAppBadge });
    Object.defineProperty(globalThis.navigator, 'clearAppBadge', { configurable: true, value: clearAppBadge });
  });
  afterEach(() => {
    delete (globalThis.navigator as unknown as { setAppBadge?: unknown }).setAppBadge;
    delete (globalThis.navigator as unknown as { clearAppBadge?: unknown }).clearAppBadge;
  });

  // The dock shows lerd's unread count, the bell's, and nothing else.
  it('follows the unread notifications', async () => {
    const { initNotify, notificationHistory, markNotificationsRead } = await import('./notify');
    initNotify();
    notificationHistory.set([
      { id: 'a', read: false },
      { id: 'b', read: false }
    ] as never);
    expect(setAppBadge).toHaveBeenLastCalledWith(2);
    markNotificationsRead();
    expect(clearAppBadge).toHaveBeenCalled();
  });

  // Every dashboard window keeps its own copy of the history, so one that read
  // them must not leave another putting the old count back on the shared badge.
  // Only reads travel: copying the history over would record an event twice.
  it('takes reads from another window without copying its history', async () => {
    const { initNotify, notificationHistory } = await import('./notify');
    initNotify();
    notificationHistory.set([{ id: 1, title: 'Linked shop', url: '#sites', read: false, at: Date.now() - 1000 }] as never);
    expect(setAppBadge).toHaveBeenLastCalledWith(1);
    const theirs = JSON.stringify([{ id: 1, title: 'From the other window', url: '#sites', read: false, at: 1 }]);
    window.dispatchEvent(new StorageEvent('storage', { key: 'lerd:notify:history', newValue: theirs }));
    expect(get(notificationHistory)).toHaveLength(1);
    const read = JSON.stringify({ url: '', at: Date.now() });
    window.dispatchEvent(new StorageEvent('storage', { key: 'lerd:notify:read', newValue: read }));
    expect(get(notificationHistory)[0].read).toBe(true);
    expect(clearAppBadge).toHaveBeenCalled();
  });

  // A window that cleared its list must not have another save the entries back.
  it('takes a clear from another window', async () => {
    const { initNotify, notificationHistory } = await import('./notify');
    initNotify();
    notificationHistory.set([{ id: 1, title: 'Linked shop', url: '#sites', read: true, at: Date.now() - 1000 }] as never);
    const cleared = JSON.stringify({ url: '', cleared: true, at: Date.now() });
    window.dispatchEvent(new StorageEvent('storage', { key: 'lerd:notify:read', newValue: cleared }));
    expect(get(notificationHistory)).toHaveLength(0);
  });

  // A click on an OS notification brings the dashboard to its route, from the
  // service worker, or from the desktop app and native popups as a fresh load.
  it('marks a notification read when its click opens the dashboard at its route', async () => {
    const { markReadAt, notificationHistory } = await import('./notify');
    notificationHistory.set([
      { id: 1, url: '#services/mysql', read: false },
      { id: 2, url: '#sites', read: false }
    ] as never);
    markReadAt('#services/mysql');
    expect(get(notificationHistory).map((r) => r.read)).toEqual([true, false]);
  });

  // An embedded dashboard such as Mailpit badges the app with its own unread
  // mail and raises its own popups; lerd's count wins and lerd tells of new mail.
  it('mutes an embedded dashboard and puts lerd’s count back', async () => {
    const { muteEmbeddedNotices, notificationHistory } = await import('./notify');
    notificationHistory.set([{ id: 'a', read: false }] as never);
    const embeddedSet = vi.fn();
    const win = { navigator: { setAppBadge: embeddedSet, clearAppBadge: vi.fn() }, Notification: MockNotification } as unknown as Window;
    muteEmbeddedNotices(win);
    await (win.navigator as unknown as { setAppBadge(n: number): Promise<void> }).setAppBadge(9);
    expect(embeddedSet).not.toHaveBeenCalled();
    expect((win as unknown as { Notification?: unknown }).Notification).toBeUndefined();
    expect(setAppBadge).toHaveBeenLastCalledWith(1);
  });
});
