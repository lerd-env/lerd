import { derived, toStore } from 'svelte/store';
import { tab, routeRest, type TabId } from '$stores/route';
import { dashboardOpen, type DashboardRef } from '$stores/dashboard';
import { serviceLabel } from '$stores/services';
import { definitionLabels } from '$lib/serviceLabels.svelte';
import { docsIndex, docsLocation, docsPageTitle } from '$stores/docs';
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

function sectionLabel(tab: TabId): string {
  switch (tab) {
    case 'dashboard':
      return m.nav_dashboard();
    case 'sites':
      return m.nav_sites();
    case 'services':
      return m.nav_services();
    case 'system':
      return m.nav_system();
    case 'plugins':
      return m.system_plugins_title();
  }
}

// Service labels arrive with the service list, often after a bookmarked page has
// opened, so they are an input of their own rather than read once.
const labels = toStore(() => [definitionLabels.services, definitionLabels.presets]);

// pageHeading is what the tab title and the screen-reader heading name. An open
// overlay covers the page beneath it, so it names them on its own, and a
// documentation page sits under Documentation as a site sits under Sites.
export const pageHeading = derived(
  [tab, routeRest, dashboardOpen, labels, docsLocation, docsIndex],
  ([$tab, $rest, $open, , $docs, $index]) => {
    const overlay = overlaySubject($open);
    const docsPage = $open?.name === 'docs' ? docsPageTitle($docs?.route ?? '', $index) : '';
    if (docsPage) return { section: overlay, subject: docsPage };
    if (overlay) return { section: '', subject: overlay };
    return { section: sectionLabel($tab), subject: pageSubject($tab, $rest) };
  }
);

// syncDocumentTitle keeps the browser tab's title on pageHeading until stopped.
export function syncDocumentTitle(installed: boolean): () => void {
  return pageHeading.subscribe((h) => {
    document.title = pageTitle(h.section, h.subject, installed);
  });
}
