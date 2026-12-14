import { describe, it, expect } from 'vitest';
import { sortSites, groupSites } from './sitesOrder';
import { UNGROUPED } from '$stores/workspaces';
import type { Site } from '$stores/sites';

function site(domain: string, lastRequestAt?: number, requestCount?: number): Site {
  return {
    domain,
    last_request_at: lastRequestAt,
    request_count: requestCount
  } as unknown as Site;
}

// wibiway was hit most recently, admin has nearly three times its request count:
// the two orderings genuinely differ, which is why both modes exist.
const list = [
  site('admin.test', 1000, 300),
  site('wibiway.test', 5000, 110),
  site('quiet.test'),
  site('dormant.test')
];

describe('sortSites', () => {
  it('orders recent by the last request the app served', () => {
    expect(sortSites(list, 'recent').map((s) => s.domain)).toEqual([
      'wibiway.test',
      'admin.test',
      'dormant.test',
      'quiet.test'
    ]);
  });

  it('orders used by request count over the window', () => {
    expect(sortSites(list, 'used').map((s) => s.domain)).toEqual([
      'admin.test',
      'wibiway.test',
      'dormant.test',
      'quiet.test'
    ]);
  });

  it('sinks sites with no traffic below every site that has some', () => {
    const sorted = sortSites([site('zzz.test', 1, 1), site('aaa.test')], 'used');
    expect(sorted.map((s) => s.domain)).toEqual(['zzz.test', 'aaa.test']);
  });

  it('leaves alpha, newest and manual untouched by traffic', () => {
    expect(sortSites(list, 'alpha').map((s) => s.domain)).toEqual([
      'admin.test',
      'dormant.test',
      'quiet.test',
      'wibiway.test'
    ]);
    expect(sortSites(list, 'newest').map((s) => s.domain)).toEqual([
      'dormant.test',
      'quiet.test',
      'wibiway.test',
      'admin.test'
    ]);
    expect(sortSites(list, 'manual').map((s) => s.domain)).toEqual(list.map((s) => s.domain));
  });

  it('does not mutate the list it is given', () => {
    const input = [site('b.test', 1, 1), site('a.test', 9, 9)];
    sortSites(input, 'recent');
    expect(input.map((s) => s.domain)).toEqual(['b.test', 'a.test']);
  });
});

describe('groupSites', () => {
  const s = (domain: string, over: Partial<Site> = {}) => ({ domain, name: domain, ...over }) as Site;

  it('sections mains by workspace in config order, ungrouped last, secondaries pinned', () => {
    const list = [
      s('zeta.test', { workspace: 'Work', group: 'z' }),
      s('api.zeta.test', { workspace: 'Work', group: 'z', group_subdomain: 'api' }),
      s('alpha.test', { workspace: 'Work' }),
      s('loose.test'),
      s('side.test', { workspace: 'Freelance' })
    ];
    const { sections } = groupSites(list, ['Freelance', 'Work'], 'alpha');
    expect(
      sections.map((x) => [x.workspace, x.groups.map((g) => [g.main.domain, ...g.secondaries.map((c) => c.domain)])])
    ).toEqual([
      ['Freelance', [['side.test']]],
      ['Work', [['alpha.test'], ['zeta.test', 'api.zeta.test']]],
      [UNGROUPED, [['loose.test']]]
    ]);
  });

  it('keeps a secondary whose main is not in the list as an orphan', () => {
    const { orphans } = groupSites([s('api.gone.test', { group: 'gone', group_subdomain: 'api' })], [], 'manual');
    expect(orphans.map((o) => o.domain)).toEqual(['api.gone.test']);
  });

  it('files a site whose workspace no longer exists under ungrouped', () => {
    const { sections } = groupSites([s('old.test', { workspace: 'Gone' })], ['Work'], 'manual');
    expect(sections.map((x) => [x.workspace, x.groups.length])).toEqual([
      ['Work', 0],
      [UNGROUPED, 1]
    ]);
  });
});
