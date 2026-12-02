import { describe, it, expect } from 'vitest';
import { overlaySubject, pageSubject, pageTitle, syncDocumentTitle } from './pageTitle';
import { tab, routeRest } from '$stores/route';
import { dashboardOpen } from '$stores/dashboard';
import { docsIndex, docsLocation } from '$stores/docs';
import { definitionLabels } from '$lib/serviceLabels.svelte';
import { flushSync } from 'svelte';

// An overlay covers the page beneath it, so it names the title instead.
describe('overlaySubject', () => {
  it('names a service dashboard by its display name', () => {
    expect(overlaySubject({ name: 'mailpit', label: 'mailpit', dashboard: '/' })).toBe('Mailpit');
    expect(overlaySubject({ name: 'rustfs', label: 'rustfs', dashboard: '/' })).toBe('RustFS');
  });

  it('names the documentation and the profiler as the rail does', () => {
    expect(overlaySubject({ name: 'docs', label: 'Documentation', dashboard: 'https://lerd.sh' })).toBe('Documentation');
    expect(overlaySubject({ name: 'profiler', label: 'Profiler', dashboard: '/_spx/' })).toBe('Profiler');
  });

  it("names a plugin page by the page's own title", () => {
    expect(overlaySubject({ name: 'plugin:relay', label: 'Relay tunnels', dashboard: '/p/', plugin: 'relay' })).toBe('Relay tunnels');
  });

  it('is empty with no overlay open', () => {
    expect(overlaySubject(null)).toBe('');
  });
});

describe('pageSubject', () => {
  it('names the open site, ignoring its sub-tab', () => {
    expect(pageSubject('sites', 'app.test/logs')).toBe('app.test');
  });

  it('names the open service by its display name', () => {
    expect(pageSubject('services', 'mysql')).toBe('MySQL');
  });

  it('is empty on a list with nothing open, and on system', () => {
    expect(pageSubject('sites', '')).toBe('');
    expect(pageSubject('system', 'nginx')).toBe('');
  });
});

describe('pageTitle', () => {
  it('reads subject, section, product', () => {
    expect(pageTitle('Sites', 'app.test')).toBe('app.test · Sites · Lerd');
  });

  it('drops an empty subject', () => {
    expect(pageTitle('System', '')).toBe('System · Lerd');
  });

  // Chromium prefixes an installed app's title unless it already starts with
  // the app name, and a plain --app window never does, so both read the same.
  it('leads with the product name inside an app window', () => {
    expect(pageTitle('Sites', 'app.test', true)).toBe('Lerd · app.test · Sites');
    expect(pageTitle('Dashboard', '', true)).toBe('Lerd · Dashboard');
  });
});

// The overlay covers the page only while it is open, so closing it has to
// bring the page's own title back.
describe('syncDocumentTitle', () => {
  it('names an open overlay, then the page again once it closes', () => {
    tab.set('sites');
    routeRest.set('app.test');
    dashboardOpen.set(null);
    const stop = syncDocumentTitle(false);
    expect(document.title).toBe('app.test · Sites · Lerd');

    dashboardOpen.set({ name: 'mailpit', label: 'mailpit', dashboard: '/' });
    expect(document.title).toBe('Mailpit · Lerd');

    dashboardOpen.set(null);
    expect(document.title).toBe('app.test · Sites · Lerd');
    stop();
  });

  // A bookmarked service page can load before the service list, so the title
  // has to pick up the definition's label once it arrives.
  it('renames a service once its definition label loads', () => {
    tab.set('services');
    routeRest.set('acme');
    dashboardOpen.set(null);
    definitionLabels.services = {};
    const stop = syncDocumentTitle(false);
    expect(document.title).toBe('Acme · Services · Lerd');

    definitionLabels.services = { acme: 'Acme Search' };
    flushSync();
    expect(document.title).toBe('Acme Search · Services · Lerd');
    stop();
    definitionLabels.services = {};
  });

  // A docs page sits under Documentation, and the title follows each page read.
  it('names the open documentation page under Documentation', () => {
    tab.set('dashboard');
    routeRest.set('');
    docsIndex.set([
      { title: 'Site Management', section: 'usage', section_label: 'Usage', slug: 'sites', route: 'usage/sites' },
      { title: 'Workers', section: 'usage', section_label: 'Usage', slug: 'workers', route: 'usage/workers' }
    ]);
    docsLocation.set({ route: 'usage/sites', anchor: '' });
    dashboardOpen.set({ name: 'docs', label: 'Documentation', dashboard: 'https://lerd.sh' });
    const stop = syncDocumentTitle(false);
    expect(document.title).toBe('Site Management · Documentation · Lerd');

    docsLocation.set({ route: 'usage/workers', anchor: '' });
    expect(document.title).toBe('Workers · Documentation · Lerd');

    dashboardOpen.set(null);
    expect(document.title).toBe('Dashboard · Lerd');
    stop();
    docsIndex.set([]);
    docsLocation.set(null);
  });

  it('leads with the product name inside an app window', () => {
    tab.set('dashboard');
    routeRest.set('');
    dashboardOpen.set({ name: 'profiler', label: 'Profiler', dashboard: '/_spx/' });
    const stop = syncDocumentTitle(true);
    expect(document.title).toBe('Lerd · Profiler');
    dashboardOpen.set(null);
    expect(document.title).toBe('Lerd · Dashboard');
    stop();
  });
});
