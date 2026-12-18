import { sharedJson } from './api';

// The dashboard's one canonical address is the nginx vhost, and the daemon names
// it since nginx may be off port 80. Settling on the :7073 fallback instead would
// ask for notifications again and deliver each one twice, as both are per-origin.
async function vhostURL(): Promise<string | undefined> {
  return (await sharedJson<{ dashboard_url?: string }>('/api/access-mode')).dashboard_url;
}

// onFallbackOrigin reports whether this page is the fallback address. A LAN
// session is served on the same port from the host's own IP and lerd.localhost
// does not resolve there, so only loopback qualifies.
export function onFallbackOrigin(): boolean {
  return (
    typeof location !== 'undefined' &&
    location.port === '7073' &&
    (location.hostname === '127.0.0.1' || location.hostname === 'localhost')
  );
}

// handOverToVhost moves the session to the vhost as soon as it answers, and is
// a no-op anywhere else. The probe is no-cors because the body is not readable
// cross-origin: what matters is that nginx accepted the connection at all, so a
// vhost that is up but broken never strands the session on a dead page.
//
// The response type is what decides it. "Did not throw" is not enough: the
// service worker answers a failed request with a synthesized error Response, so
// a stopped nginx would read as a running one and hand the session to a page
// that cannot load.
export async function handOverToVhost(): Promise<void> {
  if (!onFallbackOrigin()) return;
  let vhost: string | undefined;
  try {
    vhost = await vhostURL();
    if (!vhost) return;
    const res = await fetch(vhost + '/?lerd-probe=1', { mode: 'no-cors', cache: 'no-store' });
    if (res.type !== 'opaque' && !res.ok) return;
  } catch {
    return;
  }
  // The hash carries the route, and every notification deep link arrives on
  // this origin (the desktop app only ever loads the loopback address), so
  // dropping it here would land every click on the plain dashboard.
  location.href = vhost + '/' + location.hash;
}
