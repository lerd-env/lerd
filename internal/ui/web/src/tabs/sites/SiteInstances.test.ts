import { render } from '@testing-library/svelte';
import { describe, it, expect } from 'vitest';
import SiteInstances from './SiteInstances.svelte';
import type { Site } from '$stores/sites';

const site = {
  domain: 'acme.test',
  tls: true,
  instances: [
    {
      name: 'eu',
      domain: 'eu.acme.test',
      database: 'acme_eu',
      workers: [
        { name: 'queue', label: 'Queue Worker', running: true },
        { name: 'schedule', label: 'Task Scheduler', failing: true },
        { name: 'vite', label: 'Vite' }
      ]
    },
    { name: 'us', domain: 'us.acme.test' }
  ]
} as Site;

describe('SiteInstances', () => {
  // A built-in reads as the site's own toggle names it, not by its systemd label.
  it('lists each instance with its domain, database, and the state of its workers', () => {
    const { getByText, getAllByRole } = render(SiteInstances, { props: { site } });
    const links = getAllByRole('link').map((a) => a.getAttribute('href'));
    expect(links).toEqual(['https://eu.acme.test', 'https://us.acme.test']);
    expect(getByText('acme_eu')).toBeTruthy();
    expect(getByText('Queue').getAttribute('title')).toBe('Running');
    expect(getByText('Schedule').getAttribute('title')).toBe('Failed');
    expect(getByText('Vite')).toBeTruthy();
  });

  it("serves each instance under a worktree's label and leaves the main checkout's state out", () => {
    const { queryByText, getAllByRole } = render(SiteInstances, { props: { site, activeWorktreeBranch: 'feat' } });
    const links = getAllByRole('link').map((a) => a.getAttribute('href'));
    expect(links).toEqual(['https://feat.eu.acme.test', 'https://feat.us.acme.test']);
    expect(queryByText('acme_eu')).toBeNull();
    expect(queryByText('Queue')).toBeNull();
  });
});
