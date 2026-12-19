import { render, within } from '@testing-library/svelte';
import { describe, it, expect } from 'vitest';
import SiteIndicators from './SiteIndicators.svelte';
import { idleEnabled } from '$stores/idle';
import type { Site } from '$stores/sites';

// The moon path is distinctive enough to detect "is the sleep indicator shown".
const MOON_PATH = 'M21.752 15.002';

function hasMoon(container: HTMLElement): boolean {
  return Array.from(container.querySelectorAll('path')).some((p) =>
    (p.getAttribute('d') || '').startsWith(MOON_PATH)
  );
}

function site(overrides: Partial<Site>): Site {
  return { domain: 'app.test', name: 'app', has_queue_worker: true, ...overrides } as Site;
}

describe('SiteIndicators sleep moon', () => {
  it('shows the moon when workers are actually suspended', () => {
    const { container } = render(SiteIndicators, {
      props: { site: site({ idle_suspended: true, idle_suspended_workers: ['queue'] }) }
    });
    expect(hasMoon(container)).toBe(true);
  });

  it('hides the moon the instant workers resume, even while the idle timeout flag is still stale', () => {
    // This is the bug: on resume the engine clears idle_suspended and publishes
    // immediately, but `idle` (read from the watcher's activity file) stays true
    // for up to a tick. The moon must follow idle_suspended, not idle.
    const { container } = render(SiteIndicators, {
      props: { site: site({ idle: true, idle_suspended: false, idle_suspended_workers: [] }) }
    });
    expect(hasMoon(container)).toBe(false);
  });

  it('shows no moon for a fully running site', () => {
    const { container } = render(SiteIndicators, {
      props: { site: site({ idle: false, idle_suspended: false, queue_running: true }) }
    });
    expect(hasMoon(container)).toBe(false);
  });
});

describe('SiteIndicators share badges', () => {
  it('marks a site that is shared through a public tunnel', () => {
    const { getByTitle } = render(SiteIndicators, {
      props: { site: site({ tunnel_url: 'https://abc.trycloudflare.com' }) }
    });
    expect(getByTitle('Shared publicly on https://abc.trycloudflare.com')).toBeInTheDocument();
  });

  it('marks a site that is shared on the local network', () => {
    const { getByTitle } = render(SiteIndicators, {
      props: { site: site({ lan_share_url: 'http://192.168.1.10:8080' }) }
    });
    expect(getByTitle('Shared on your network at http://192.168.1.10:8080')).toBeInTheDocument();
  });

  // The list has one row per site, so a share on a branch still has to show up
  // against the site it belongs to.
  it('counts a share on one of the site worktrees', () => {
    const { getByTitle } = render(SiteIndicators, {
      props: {
        site: site({
          worktrees: [{ branch: 'feat', tunnel_url: 'https://branch.serveo.net' }]
        } as Partial<Site>)
      }
    });
    expect(getByTitle('Shared publicly on https://branch.serveo.net')).toBeInTheDocument();
  });

  it('shows nothing for a site that is not shared', () => {
    const { queryByTitle } = render(SiteIndicators, { props: { site: site({}) } });
    expect(queryByTitle(/^Shared/)).not.toBeInTheDocument();
  });
});

describe('SiteIndicators for screen readers', () => {
  it('names the sharing icons instead of hiding them in a tooltip', () => {
    const { getByRole } = render(SiteIndicators, {
      props: { site: site({ tunnel_url: 'https://x.example', lan_share_url: 'http://192.168.1.2:8000' }) }
    });
    expect(getByRole('img', { name: /^Shared publicly/ })).toBeInTheDocument();
    expect(getByRole('img', { name: /^Shared on your network/ })).toBeInTheDocument();
  });

  it('says a worker is failing', () => {
    const { getByRole } = render(SiteIndicators, {
      props: { site: site({ has_queue_worker: true, queue_failing: true } as Partial<Site>) }
    });
    expect(getByRole('img', { name: /fail/i })).toBeInTheDocument();
  });

  it('says how many workers are running', () => {
    const { getByRole } = render(SiteIndicators, {
      props: { site: site({ queue_running: true, schedule_running: true }) }
    });
    expect(getByRole('img', { name: '2 workers running: Queue worker, Scheduler' })).toBeInTheDocument();
  });

  it('says the site is asleep', () => {
    const { getByRole } = render(SiteIndicators, {
      props: { site: site({ idle_suspended: true, idle_suspended_workers: ['queue'] }) }
    });
    expect(getByRole('img', { name: /^Workers suspended/ })).toBeInTheDocument();
  });

  it('names the workers a sleeping site suspended', () => {
    const { getByRole } = render(SiteIndicators, {
      props: { site: site({ idle_suspended: true, idle_suspended_workers: ['queue', 'schedule'] }) }
    });
    expect(getByRole('img', { name: /^Workers suspended.* Queue worker, Scheduler$/ })).toBeInTheDocument();
  });
});

describe('SiteIndicators pinned coffee', () => {
  const PINNED = 'Pinned, never idle-suspended';

  it('shows the coffee for a pinned site and not for others', () => {
    idleEnabled.set(true);
    const pinned = render(SiteIndicators, { props: { site: site({ pinned: true, queue_running: true }) } });
    expect(pinned.getByRole('img', { name: PINNED })).toBeInTheDocument();
    const plain = render(SiteIndicators, { props: { site: site({ queue_running: true }) } });
    expect(within(plain.container).queryByRole('img', { name: PINNED })).toBeNull();
  });

  // The same cup the site page shows: green, explained by lerd's tooltip on hover.
  it('explains the coffee on hover the way the site page does', () => {
    idleEnabled.set(true);
    const { getByRole } = render(SiteIndicators, { props: { site: site({ pinned: true }) } });
    const cup = getByRole('img', { name: PINNED });
    expect(cup).not.toHaveAttribute('title');
    expect(cup).toHaveClass('text-emerald-500');
    cup.dispatchEvent(new MouseEvent('mouseenter'));
    expect(document.querySelector('[role="tooltip"]')?.textContent).toBe(PINNED);
    cup.dispatchEvent(new MouseEvent('mouseleave'));
  });

  // Like a stopped service's cup, a paused site's goes gray.
  it('grays the coffee on a paused site', () => {
    idleEnabled.set(true);
    const { getByRole } = render(SiteIndicators, { props: { site: site({ pinned: true, paused: true }) } });
    const cup = getByRole('img', { name: PINNED });
    expect(cup).toHaveClass('text-gray-400');
    expect(cup).not.toHaveClass('text-emerald-500');
  });

  it('hides the coffee while idle-suspend is off', () => {
    idleEnabled.set(false);
    const { queryByRole } = render(SiteIndicators, { props: { site: site({ pinned: true }) } });
    expect(queryByRole('img', { name: PINNED })).toBeNull();
  });
});

// The tooltip each worker dot shows on hover, in row order.
function dotTooltips(container: HTMLElement): string[] {
  const group = container.querySelector('[aria-label*="workers running"], [aria-label^="Workers suspended"]');
  const dots = Array.from(group!.querySelectorAll('.rounded-full')).map((d) => d.parentElement!);
  return dots.map((dot) => {
    dot.dispatchEvent(new MouseEvent('mouseenter'));
    const text = document.querySelector('[role="tooltip"]')?.textContent ?? '';
    dot.dispatchEvent(new MouseEvent('mouseleave'));
    return text;
  });
}

describe('SiteIndicators worker tooltips', () => {
  it('names each running worker on its own dot', () => {
    const { container } = render(SiteIndicators, {
      props: { site: site({ queue_running: true, schedule_running: true }) }
    });
    expect(dotTooltips(container)).toEqual(['Queue worker', 'Scheduler']);
  });

  it('uses the framework label for a framework worker', () => {
    const { container } = render(SiteIndicators, {
      props: {
        site: site({ framework_workers: [{ name: 'pulse', label: 'Pulse', running: true }] } as Partial<Site>)
      }
    });
    expect(dotTooltips(container)).toEqual(['Pulse']);
  });

  it('names the suspended workers while the site sleeps', () => {
    const { container } = render(SiteIndicators, {
      props: { site: site({ idle_suspended: true, idle_suspended_workers: ['queue', 'schedule'] }) }
    });
    expect(dotTooltips(container)).toEqual(['Queue worker', 'Scheduler']);
  });
});

describe('SiteIndicators instances', () => {
  it('marks a site that runs as instances, beside the worktree mark', () => {
    const { getByLabelText, container } = render(SiteIndicators, {
      props: {
        site: site({
          instances: [{ name: 'eu', domain: 'eu.app.test' }],
          worktrees: [{ branch: 'feat', domain: 'feat.app.test' }]
        })
      }
    });
    const marks = Array.from(container.querySelectorAll('[role="img"]')).map((e) => e.getAttribute('aria-label'));
    expect(marks.indexOf('Instances')).toBe(marks.indexOf('Git Worktrees') - 1);
    expect(getByLabelText('Instances')).toBeInTheDocument();
  });

  it('leaves the mark off a site without instances', () => {
    const { queryByLabelText } = render(SiteIndicators, { props: { site: site({}) } });
    expect(queryByLabelText('Instances')).toBeNull();
  });
});

// Every app of a project carries the project's icon, the entry and the rest
// alike, as a site with instances carries the stacked one.
describe('SiteIndicators project icon', () => {
  it('names the project on any app of it', () => {
    for (const s of [site({ project: 'acme', group: 'acme-edge' }), site({ project: 'acme', group: 'acme-edge', group_subdomain: 'web' })]) {
      const { container, unmount } = render(SiteIndicators, { props: { site: s } });
      const icon = within(container).getByRole('img', { name: 'project acme' });
      expect(icon.getAttribute('title')).toBe('project acme');
      unmount();
    }
  });

  it('shows none on a site outside a project', () => {
    const { container } = render(SiteIndicators, { props: { site: site({}) } });
    expect(within(container).queryByRole('img', { name: /^project / })).toBeNull();
  });
});
