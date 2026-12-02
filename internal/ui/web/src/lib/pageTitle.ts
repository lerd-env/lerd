import type { TabId } from '$stores/route';
import type { DashboardRef } from '$stores/dashboard';
import { serviceLabel } from '$stores/services';
import { m } from '../paraglide/messages.js';

// pageSubject is the thing the open view is about, for the tab title and the
// screen-reader heading. System items are left out: their names live in markup.
export function pageSubject(tab: TabId, rest: string): string {
  const id = rest.split('/')[0];
  if (!id) return '';
  if (tab === 'sites') return id;
  if (tab === 'services') return serviceLabel(id);
  return '';
}

// overlaySubject names an open overlay, a service's dashboard, the docs, the
// profiler or a plugin page, which covers the page beneath it in the title.
export function overlaySubject(ref: DashboardRef | null): string {
  if (!ref) return '';
  if (ref.plugin) return ref.label || ref.name;
  if (ref.name === 'docs') return m.nav_documentation();
  if (ref.name === 'profiler') return m.nav_profiler();
  return serviceLabel(ref.name);
}

// An app window leads with the product name: an installed app's window then
// leaves its own prefix off, and a --app window, which never adds one, still
// names Lerd.
export function pageTitle(section: string, subject: string, installed = false): string {
  const parts = [subject, section].filter(Boolean);
  return (installed ? ['Lerd', ...parts] : [...parts, 'Lerd']).join(' · ');
}
