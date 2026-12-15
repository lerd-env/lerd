import { render, fireEvent, waitFor } from '@testing-library/svelte';
import { describe, it, expect, vi } from 'vitest';
import { readable } from 'svelte/store';
import type { Analytics } from '$stores/analytics';

// Two requests to the same URI in the same millisecond are real (Reverb/websocket
// bursts) and the durable store has no unique constraint, so the Recent list can
// receive rows that share (at_millis, uri). Its {#each} key must stay unique or
// Svelte 5 throws a duplicate-key error at render and blanks the tab.
const analytics: Analytics = {
  site: 'whitewaters',
  range: '1h',
  samples: 2,
  cold_starts: 0,
  median_millis: 5,
  p95_millis: 9,
  status: { c2xx: 2, c3xx: 0, c4xx: 0, c5xx: 0 },
  distribution: [],
  throughput: [],
  routes: [
    {
      route: 'GET /reports/:id',
      method: 'GET',
      example: '/reports/7',
      p50_millis: 40,
      p95_millis: 500,
      recent_p95_millis: 500,
      multiplier: 10,
      samples: 10,
      slowest: { at_millis: 1783501663000, uri: '/reports/9', status: 200, millis: 900 }
    }
  ],
  recent: [
    { at_millis: 1783501663287, method: 'POST', route: 'POST /broadcasting/auth', uri: '/broadcasting/auth', status: 200, millis: 4, cold: false },
    { at_millis: 1783501663287, method: 'POST', route: 'POST /broadcasting/auth', uri: '/broadcasting/auth', status: 200, millis: 6, cold: false }
  ],
  excluded: []
};

const loadSiteAnalytics = vi.fn(async () => analytics);
const removeRecorded = vi.fn(async () => {});
const unexcludeRoute = vi.fn(async () => {});

vi.mock('$stores/analytics', () => ({
  loadSiteAnalytics: (...args: unknown[]) => loadSiteAnalytics(...(args as [])),
  removeRecorded: (...args: unknown[]) => removeRecorded(...(args as [])),
  unexcludeRoute: (...args: unknown[]) => unexcludeRoute(...(args as [])),
  TIME_RANGES: ['15m', '1h', '24h', '7d']
}));

vi.mock('$stores/profiler', async () => {
  const { writable } = await import('svelte/store');
  return {
    profilerEnabled: writable(true),
    setProfiler: vi.fn(async () => {}),
    captureCount: vi.fn(async () => 0),
    waitForCapture: vi.fn(async () => true)
  };
});
vi.mock('$stores/dashboard', () => ({ openProfiler: vi.fn(), openProfilerReport: vi.fn() }));
vi.mock('$lib/ws', async (actual) => ({ ...(await actual<typeof import('$lib/ws')>()), watchRequests: vi.fn(() => unwatchRequests) }));
const unwatchRequests = vi.fn();
vi.mock('$stores/queries', async (actual) => ({ ...(await actual<typeof import('$stores/queries')>()), setDebugCapture: vi.fn(async () => {}) }));

import SiteRequestTiming from './SiteRequestTiming.svelte';
import { profilerEnabled, setProfiler, captureCount, waitForCapture } from '$stores/profiler';
import { openProfiler, openProfilerReport } from '$stores/dashboard';
import { m } from '../../paraglide/messages.js';
import { watchRequests, wsMessage } from '$lib/ws';
import { status as dumpsStatus, type DumpsStatus } from '$stores/dumps';
import { setDebugCapture } from '$stores/queries';

// The profiler starts armed for the tests that are only about the navigation.
function resetProfilerMocks(enabled = true) {
  profilerEnabled.set(enabled);
  vi.mocked(setProfiler).mockClear();
  vi.mocked(captureCount).mockClear().mockResolvedValue(0);
  vi.mocked(waitForCapture).mockClear().mockResolvedValue(true);
  vi.mocked(openProfiler).mockClear();
}

describe('SiteRequestTiming Recent list', () => {
  it('renders same-millisecond, same-URI rows without a duplicate-key crash', async () => {
    const { getByRole, findByText, getAllByText } = render(SiteRequestTiming, {
      props: { site: { domain: 'whitewaters', can_profile: true } }
    });

    // Wait for the loaded view, then switch to the Recent tab.
    await findByText(m.sites_timing_recent());
    await fireEvent.click(getByRole('button', { name: m.sites_timing_recent() }));

    // Both colliding rows render; without a unique key the keyed each throws.
    await waitFor(() => {
      expect(getAllByText('/broadcasting/auth').length).toBe(2);
    });
  });

  // The route button jumps to the Debug tab while a request's opens its lenses in
  // place, so sharing the eye made the two read as the same action.
  it('draws the route Debug jump with a different icon than a request inspect', async () => {
    dumpsStatus.set({ enabled: true } as DumpsStatus);
    loadSiteAnalytics.mockResolvedValueOnce({ ...analytics, recent: [{ ...analytics.recent[0], rid: 'r1' }] });
    const { getByRole, findAllByRole, findByText } = render(SiteRequestTiming, {
      props: { site: { domain: 'whitewaters', can_profile: true } }
    });
    const routeIcon = (await findAllByRole('button', { name: m.sites_timing_inspectRoute() }))[0].querySelector('path')?.getAttribute('d');
    await findByText(m.sites_timing_recent());
    await fireEvent.click(getByRole('button', { name: m.sites_timing_recent() }));
    const requestIcon = (await findAllByRole('button', { name: m.sites_timing_inspectRequest() }))[0].querySelector('path')?.getAttribute('d');
    expect(routeIcon).toBeTruthy();
    expect(requestIcon).toBeTruthy();
    expect(routeIcon).not.toBe(requestIcon);
    dumpsStatus.set(null);
  });
});

// A request SPX profiled stays inspectable after its debug events are gone, and
// its dialog opens on the flame graph.
describe('SiteRequestTiming profiled request', () => {
  it('opens the flame graph of a profiled request from its dialog', async () => {
    loadSiteAnalytics.mockResolvedValueOnce({
      ...analytics,
      recent: [{ at_millis: 1783501663287, method: 'GET', route: 'GET /', uri: '/', status: 200, millis: 30, cold: false, profile_key: 'spx-full-9' }]
    } as Analytics);
    const { findByText, getByRole, findByRole } = render(SiteRequestTiming, { props: { site: { domain: 'whitewaters', can_profile: true } } });
    await findByText(m.sites_timing_recent());
    await fireEvent.click(getByRole('button', { name: m.sites_timing_recent() }));

    await fireEvent.click(await findByRole('button', { name: m.sites_timing_inspectRequest() }));
    await fireEvent.click(await findByRole('button', { name: m.timeline_flameGraph() }));
    expect(openProfilerReport).toHaveBeenCalledWith('spx-full-9');
  });
});

// Recent requests page 20 at a time while the server says there are more.
describe('SiteRequestTiming recent paging', () => {
  it('asks for 20 more when Show more is clicked', async () => {
    loadSiteAnalytics.mockClear();
    loadSiteAnalytics.mockResolvedValueOnce({ ...analytics, recent_more: true } as Analytics);
    const { findByText, getByRole, findByRole } = render(SiteRequestTiming, { props: { site: { domain: 'whitewaters', can_profile: true } } });
    await findByText(m.sites_timing_recent());
    await fireEvent.click(getByRole('button', { name: m.sites_timing_recent() }));

    await fireEvent.click(await findByRole('button', { name: m.sites_timing_showMore() }));
    await waitFor(() => expect((loadSiteAnalytics.mock.calls as unknown[][]).at(-1)?.[3]).toBe(40));
  });
});

// A slower read of a smaller page must not land on top of a bigger one asked after it.
describe('SiteRequestTiming recent paging out of order', () => {
  it('keeps the newest page when an older read finishes last', async () => {
    const row = (uri: string) => ({ at_millis: 1783501663287, method: 'GET', route: 'GET ' + uri, uri, status: 200, millis: 5, cold: false });
    let finishOlder: (a: Analytics) => void = () => {};
    const older = new Promise<Analytics>((r) => (finishOlder = r));
    loadSiteAnalytics.mockImplementation(((_d: string, _r: string, _b: string, recent = 20) => {
      if (recent === 40) return older;
      return Promise.resolve({ ...analytics, recent: [row(recent === 60 ? '/newest' : '/first')], recent_more: true } as Analytics);
    }) as unknown as () => Promise<Analytics>);
    const { findByText, getByRole, findByRole, queryByText } = render(SiteRequestTiming, { props: { site: { domain: 'whitewaters', can_profile: true } } });
    await findByText(m.sites_timing_recent());
    await fireEvent.click(getByRole('button', { name: m.sites_timing_recent() }));

    await fireEvent.click(await findByRole('button', { name: m.sites_timing_showMore() }));
    await fireEvent.click(await findByRole('button', { name: m.sites_timing_showMore() }));
    await findByText('/newest');
    finishOlder({ ...analytics, recent: [row('/older')], recent_more: true } as Analytics);
    await new Promise((r) => setTimeout(r, 0));
    expect(queryByText('/older')).toBeNull();
    loadSiteAnalytics.mockImplementation(async () => analytics);
  });
});

// A route's time bar opens the slowest request recorded for it, but only when
// something of that request is left to show: its debug events or an SPX profile.
describe('SiteRequestTiming slowest request', () => {
  const withSlowest = (slowest: NonNullable<Analytics['routes'][number]['slowest']>) =>
    ({ ...analytics, routes: [{ ...analytics.routes[0], slowest }] }) as Analytics;
  const site = { domain: 'whitewaters', can_profile: true };

  it('opens the route slowest request from its time bar', async () => {
    loadSiteAnalytics.mockResolvedValueOnce(withSlowest({ ...analytics.routes[0].slowest!, profile_key: 'spx-1' }));
    const { findByRole, findByText } = render(SiteRequestTiming, { props: { site } });
    await fireEvent.click(await findByRole('button', { name: m.sites_timing_openSlowest({ ms: '900 ms' }) }));
    expect(await findByText('GET /reports/9')).toBeTruthy();
  });

  it('asks for debug capture instead of opening an empty request while capture is off', async () => {
    dumpsStatus.set({ enabled: false } as DumpsStatus);
    const { findByLabelText, queryByRole } = render(SiteRequestTiming, { props: { site } });
    expect(await findByLabelText(m.sites_timing_slowestCaptureOff())).toBeTruthy();
    expect(queryByRole('button', { name: m.sites_timing_openSlowest({ ms: '900 ms' }) })).toBeNull();
  });

  it('offers to turn debug capture on right under the list', async () => {
    dumpsStatus.set({ enabled: false } as DumpsStatus);
    const { findByRole } = render(SiteRequestTiming, { props: { site } });
    expect(await findByRole('status')).toHaveTextContent(m.sites_timing_captureOffHint());
    await fireEvent.click(await findByRole('button', { name: m.sites_timing_captureTurnOn() }));
    expect(setDebugCapture).toHaveBeenCalledWith(true);
  });

  it('says nothing of the request was kept when capture is on', async () => {
    dumpsStatus.set({ enabled: true } as DumpsStatus);
    const { findByLabelText, queryByRole } = render(SiteRequestTiming, { props: { site } });
    expect(await findByLabelText(m.sites_timing_slowestNotKept())).toBeTruthy();
    expect(queryByRole('button', { name: m.sites_timing_openSlowest({ ms: '900 ms' }) })).toBeNull();
    expect(queryByRole('button', { name: m.sites_timing_captureTurnOn() })).toBeNull();
    dumpsStatus.set(null);
  });
});

// A worktree is served from its own subdomain, so the panel must both ask for the
// branch's timing and send its route links there. It used to open the parent's
// domain, profiling a route on the wrong checkout.
describe('SiteRequestTiming on a worktree', () => {
  const site = {
    domain: 'whitewaters.test',
    tls: true,
    can_profile: true,
    worktrees: [{ branch: 'feature-x', domain: 'feature-x.whitewaters.test' }]
  };

  it('loads the branch and opens routes on the worktree domain', async () => {
    loadSiteAnalytics.mockClear();
    resetProfilerMocks();
    const open = vi.fn();
    vi.stubGlobal('open', open);

    const { findByRole } = render(SiteRequestTiming, {
      props: {
        site,
        activeWorktreeBranch: 'feature-x'
      }
    });

    await waitFor(() => {
      expect(loadSiteAnalytics).toHaveBeenCalledWith('whitewaters.test', '1h', 'feature-x', 20, '');
    });

    // The slow route's own row is the profile trigger; its accessible name is the
    // method and path it renders.
    await fireEvent.click(await findByRole('button', { name: m.sites_reqstats_profile() }));
    await waitFor(() => {
      expect(open).toHaveBeenCalledWith('https://feature-x.whitewaters.test/reports/7', '_blank');
    });
  });
});

// A localhost site is served over plain HTTP (no mkcert cert), so profiling a
// route must open http://, not https:// which throws a certificate error.
describe('SiteRequestTiming on a localhost site', () => {
  const site = { domain: 'whitewaters.localhost', can_profile: true };

  it('profiles routes over http on an unsecured localhost site', async () => {
    loadSiteAnalytics.mockClear();
    resetProfilerMocks();
    const open = vi.fn();
    vi.stubGlobal('open', open);

    const { findByRole } = render(SiteRequestTiming, { props: { site } });

    await fireEvent.click(await findByRole('button', { name: m.sites_reqstats_profile() }));
    await waitFor(() => {
      expect(open).toHaveBeenCalledWith('http://whitewaters.localhost/reports/7', '_blank');
    });
  });
});

// Arming and firing the request are not enough on their own: the report only
// exists once SPX has written it, so the handover to the profiler has to wait for
// the capture rather than happen in the same tick as the navigation.
describe('SiteRequestTiming profiling a slow route', () => {
  const site = { domain: 'whitewaters.test', tls: true, can_profile: true };

  it('opens the profiler only once the request has been captured', async () => {
    resetProfilerMocks();
    let landed: (v: boolean) => void = () => {};
    vi.mocked(captureCount).mockResolvedValue(4);
    vi.mocked(waitForCapture).mockReturnValue(new Promise<boolean>((r) => (landed = r)));
    const open = vi.fn();
    vi.stubGlobal('open', open);

    const { findByRole, findByText } = render(SiteRequestTiming, { props: { site } });
    await fireEvent.click(await findByRole('button', { name: m.sites_reqstats_profile() }));

    // The request is out and the wait is on, but SPX has nothing to show yet.
    await findByText(m.sites_reqstats_profileWaiting());
    expect(openProfiler).not.toHaveBeenCalled();
    // One tab, opened at the real URL. A blank tab held open across the arming
    // wait is an about:blank the desktop is asked to find an application for.
    expect(open.mock.calls).toEqual([['https://whitewaters.test/reports/7', '_blank']]);
    // The count taken before the request is what the wait measures against.
    expect(waitForCapture).toHaveBeenCalledWith('whitewaters.test', 'GET /reports/:id', 4);

    landed(true);
    await waitFor(() => expect(openProfiler).toHaveBeenCalled());
  });

  it('reports a request the profiler never saw instead of opening an empty report list', async () => {
    resetProfilerMocks();
    vi.mocked(waitForCapture).mockResolvedValue(false);
    vi.stubGlobal('open', vi.fn(() => ({ location: { href: '' } })));

    const { findByRole, findByText } = render(SiteRequestTiming, { props: { site } });
    await fireEvent.click(await findByRole('button', { name: m.sites_reqstats_profile() }));

    await findByText(m.sites_reqstats_profileMissed());
    expect(openProfiler).not.toHaveBeenCalled();
  });

  // The profiler is global and profiles every FPM site while it is on, which is a
  // lot to leave behind for one click on one route.
  it('puts the profiler back when the click was what armed it', async () => {
    resetProfilerMocks(false);
    vi.stubGlobal('open', vi.fn(() => ({ location: { href: '' } })));

    const { findByRole } = render(SiteRequestTiming, { props: { site } });
    await fireEvent.click(await findByRole('button', { name: m.sites_reqstats_profile() }));

    await waitFor(() => expect(vi.mocked(setProfiler).mock.calls).toEqual([[true], [false]]));
  });

  it('leaves a profiler that was already armed alone', async () => {
    resetProfilerMocks(true);
    vi.stubGlobal('open', vi.fn(() => ({ location: { href: '' } })));

    const { findByRole } = render(SiteRequestTiming, { props: { site } });
    await fireEvent.click(await findByRole('button', { name: m.sites_reqstats_profile() }));

    await waitFor(() => expect(openProfiler).toHaveBeenCalled());
    expect(setProfiler).not.toHaveBeenCalled();
  });
});

// A route with no example, or one that isn't a GET, has no URL to open. Arming is
// global and rewrites every FPM vhost, so it must not happen for a click that
// could only ever land on an empty report.
describe('SiteRequestTiming on a route it cannot open', () => {
  it('does not arm the profiler for a POST route', async () => {
    resetProfilerMocks(false);
    const post = {
      ...analytics,
      routes: [
        { route: 'POST /checkout', method: 'POST', example: '/checkout', p50_millis: 40, p95_millis: 900, recent_p95_millis: 900, multiplier: 10, samples: 10 }
      ]
    } as Analytics;
    loadSiteAnalytics.mockResolvedValueOnce(post);
    const open = vi.fn();
    vi.stubGlobal('open', open);

    const { findAllByText, getByRole } = render(SiteRequestTiming, {
      props: { site: { domain: 'whitewaters.test', can_profile: true } }
    });

    await findAllByText('/checkout');
    expect((getByRole('button', { name: m.sites_reqstats_profileOnly() }) as HTMLButtonElement).disabled).toBe(true);
    expect(setProfiler).not.toHaveBeenCalled();
    expect(open).not.toHaveBeenCalled();
  });
});

// Removing history is destructive and the checkbox in the same modal is what
// makes it permanent, so the confirmation has to be what sends either one.
describe('SiteRequestTiming removing recorded traffic', () => {
  const site = { domain: 'whitewaters.test', tls: true, can_profile: true };

  function resetRemoveMocks() {
    loadSiteAnalytics.mockClear().mockResolvedValue(analytics);
    removeRecorded.mockClear();
    unexcludeRoute.mockClear();
  }

  it('drops a route only after the modal is confirmed', async () => {
    resetRemoveMocks();
    const { findAllByRole, findByRole } = render(SiteRequestTiming, { props: { site } });

    const buttons = await findAllByRole('button', { name: m.sites_timing_removeRow() });
    await fireEvent.click(buttons[0]);
    expect(removeRecorded).not.toHaveBeenCalled();

    await fireEvent.click(await findByRole('button', { name: m.sites_timing_removeConfirm() }));
    await waitFor(() => {
      expect(removeRecorded).toHaveBeenCalledWith('whitewaters.test', {
        route: 'GET /reports/:id',
        branch: '',
        instance: '',
        exclude: false
      });
    });
  });

  it('sends the exclusion when the checkbox is ticked', async () => {
    resetRemoveMocks();
    const { findAllByRole, findByRole } = render(SiteRequestTiming, { props: { site } });

    await fireEvent.click((await findAllByRole('button', { name: m.sites_timing_removeRow() }))[0]);
    await fireEvent.click(await findByRole('checkbox'));
    await fireEvent.click(await findByRole('button', { name: m.sites_timing_removeConfirm() }));

    await waitFor(() => {
      expect(removeRecorded).toHaveBeenCalledWith('whitewaters.test', {
        route: 'GET /reports/:id',
        branch: '',
        instance: '',
        exclude: true
      });
    });
  });

  // A recent row is one request, so its button must name that request and not
  // sweep away every other hit on the same route.
  it('removes a single request from the recent list', async () => {
    resetRemoveMocks();
    const { getByRole, findByText, findAllByRole, findByRole } = render(SiteRequestTiming, {
      props: { site }
    });
    await findByText(m.sites_timing_recent());
    await fireEvent.click(getByRole('button', { name: m.sites_timing_recent() }));

    const buttons = await findAllByRole('button', { name: m.sites_timing_removeRow() });
    await fireEvent.click(buttons[buttons.length - 1]);
    await fireEvent.click(await findByRole('button', { name: m.sites_timing_removeConfirm() }));

    await waitFor(() => {
      expect(removeRecorded).toHaveBeenCalledWith('whitewaters.test', {
        route: 'POST /broadcasting/auth',
        branch: '',
        instance: '',
        exclude: false,
        uri: '/broadcasting/auth',
        at_millis: 1783501663287
      });
    });
  });

  // Excluded routes are a rare housekeeping list, so they live behind the cog
  // rather than as a card sitting under the panel on every visit.
  it('lists excluded routes behind the cog and puts one back under observation', async () => {
    resetRemoveMocks();
    loadSiteAnalytics.mockResolvedValue({ ...analytics, excluded: ['GET /health'] } as Analytics);

    const { findByRole, queryByText } = render(SiteRequestTiming, { props: { site } });
    await findByRole('button', { name: m.sites_timing_excludedManage() });
    expect(queryByText('GET /health')).toBeNull();

    await fireEvent.click(await findByRole('button', { name: m.sites_timing_excludedManage() }));
    await fireEvent.click(await findByRole('button', { name: m.sites_timing_unexclude() }));
    await waitFor(() => {
      expect(unexcludeRoute).toHaveBeenCalledWith('whitewaters.test', 'GET /health', '');
    });
  });
});

// SPX lives in the FPM image, so a site served by FrankenPHP, a custom container
// or a host-proxy dev server has nothing to profile. The slow routes still read,
// they just aren't a profile trigger.
describe('SiteRequestTiming on a site SPX cannot profile', () => {
  it('lists the slow route without making it clickable', async () => {
    const { findAllByText, queryByRole } = render(SiteRequestTiming, {
      props: { site: { domain: 'nuxtapp.test', can_profile: false } }
    });

    await findAllByText('/reports/:id');
    expect(queryByRole('button', { name: m.sites_reqstats_profile() })).toBeNull();
  });
});

// The list follows the site live: the page names its site on the dashboard
// socket, reloads when the server says that site has a new request, and lets go
// of it when it leaves.
describe('SiteRequestTiming live updates', () => {
  it('reloads on a nudge for its own site only and stops watching on unmount', async () => {
    vi.mocked(watchRequests).mockClear();
    unwatchRequests.mockClear();
    const { findByText, unmount } = render(SiteRequestTiming, {
      props: { site: { domain: 'whitewaters', can_profile: true }, activeWorktreeBranch: 'feature' }
    });
    await findByText(m.sites_timing_recent());
    expect(watchRequests).toHaveBeenLastCalledWith('whitewaters', 'feature', '');

    loadSiteAnalytics.mockClear();
    wsMessage.set({ type: 'requests', domain: 'other', branch: 'feature' });
    wsMessage.set({ type: 'requests', domain: 'whitewaters', branch: '' });
    expect(loadSiteAnalytics).not.toHaveBeenCalled();
    wsMessage.set({ type: 'requests', domain: 'whitewaters', branch: 'feature' });
    expect(loadSiteAnalytics).toHaveBeenCalledTimes(1);

    unmount();
    expect(unwatchRequests).toHaveBeenCalledTimes(1);
  });

  it('does not reload when the sites snapshot hands over the same site again', async () => {
    vi.mocked(watchRequests).mockClear();
    const { findByText, rerender } = render(SiteRequestTiming, {
      props: { site: { domain: 'whitewaters', can_profile: true } }
    });
    await findByText(m.sites_timing_recent());
    loadSiteAnalytics.mockClear();
    vi.mocked(watchRequests).mockClear();

    await rerender({ site: { domain: 'whitewaters', can_profile: true }, activeWorktreeBranch: '' });

    expect(loadSiteAnalytics).not.toHaveBeenCalled();
    expect(watchRequests).not.toHaveBeenCalled();
  });
});

// Each instance's requests are timed apart, so the panel loads and follows the
// picked instance's alone.
describe('SiteRequestTiming on a picked instance', () => {
  it('loads and watches the picked instance', async () => {
    loadSiteAnalytics.mockClear();
    vi.mocked(watchRequests).mockClear();
    render(SiteRequestTiming, { props: { site: { domain: 'acme.test' }, instance: 'eu' } });
    await waitFor(() => expect((loadSiteAnalytics.mock.calls as unknown[][]).at(-1)?.[4]).toBe('eu'));
    expect(watchRequests).toHaveBeenCalledWith('acme.test', '', 'eu');
  });
});
