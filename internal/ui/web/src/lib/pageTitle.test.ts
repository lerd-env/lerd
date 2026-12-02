import { describe, it, expect } from 'vitest';
import { overlaySubject, pageSubject, pageTitle } from './pageTitle';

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
