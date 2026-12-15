import { render, screen, within, fireEvent } from '@testing-library/svelte';
import { get } from 'svelte/store';
import { modal } from '$stores/modals';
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

  it("lists the project's apps, the entry first, and where they are edited", () => {
    render(GroupModal, { props: { site: server } });
    expect(screen.getByText('Project acme')).toBeInTheDocument();
    expect(screen.queryByText('Group')).toBeNull();
    const line = screen.getByText((_, el) => el?.tagName === 'P' && el.textContent?.trim() === "To change these, edit apps: in the project's root .lerd.yaml.");
    expect([...line.querySelectorAll('.font-mono')].map((el) => el.textContent)).toEqual(['apps:', '.lerd.yaml']);
    const domains = within(screen.getByRole('list')).getAllByText(/acme\.test$/).map((el) => el.textContent);
    expect(domains).toEqual(['acme.test', 'server.acme.test']);
  });

  it("opens an app's page from its row and closes the dialog", async () => {
    modal.set({ kind: 'group', site: server } as never);
    render(GroupModal, { props: { site: server } });
    await fireEvent.click(screen.getByRole('button', { name: /^Running acme\.test|acme\.test acme-edge/ }));
    expect(location.hash).toBe('#sites/acme.test');
    expect(get(modal).kind).toBeNull();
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

describe('GroupModal on a hand-made group', () => {
  it('keeps the Group title', () => {
    const main = { name: 'shop', domain: 'shop.test', group: 'shop' } as unknown as Site;
    const admin = { name: 'admin', domain: 'admin.shop.test', group: 'shop', group_subdomain: 'admin', group_main_domain: 'shop.test' } as unknown as Site;
    sites.set([main, admin]);
    render(GroupModal, { props: { site: admin } });
    expect(screen.getByText('Group')).toBeInTheDocument();
    expect(screen.queryByText(/^Project /)).toBeNull();
  });
});
