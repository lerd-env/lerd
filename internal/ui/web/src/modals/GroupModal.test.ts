import { render, screen } from '@testing-library/svelte';
import { describe, it, expect, beforeEach } from 'vitest';
import GroupModal from './GroupModal.svelte';
import { sites, type Site } from '$stores/sites';

const edge = { name: 'acme-edge', domain: 'acme.test', group: 'acme-edge', project: 'acme' } as unknown as Site;
const server = {
  name: 'acme-server',
  domain: 'server.acme.test',
  group: 'acme-edge',
  group_subdomain: 'server',
  group_main_domain: 'acme.test',
  project: 'acme'
} as unknown as Site;

// A project's root .lerd.yaml sets its apps' group, and the server refuses an
// edit, so the dialog names the project and offers no edit it would refuse.
describe('GroupModal on an app of a project', () => {
  beforeEach(() => sites.set([server, edge]));

  it('names the project and lists its apps, the entry first', () => {
    render(GroupModal, { props: { site: server } });
    expect(screen.getByText(/app of project acme/)).toBeInTheDocument();
    const domains = screen.getAllByText(/acme\.test$/).map((el) => el.textContent);
    expect(domains).toEqual(['acme.test', 'server.acme.test']);
  });

  it('keeps sharing the main database and drops the group edits', () => {
    render(GroupModal, { props: { site: server } });
    expect(screen.getByText("Share the main's database")).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: /ungroup/i })).toBeNull();
    expect(screen.queryByRole('textbox')).toBeNull();
  });

  it('offers the entry no secondary to add or group to dissolve', () => {
    render(GroupModal, { props: { site: edge } });
    expect(screen.queryByRole('button', { name: /dissolve/i })).toBeNull();
    expect(screen.queryByText("Share the main's database")).toBeNull();
  });
});
