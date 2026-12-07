import { render, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, vi, beforeEach } from 'vitest';
import SiteTinkerTab from './SiteTinkerTab.svelte';
import type { Site } from '$stores/sites';

// Monaco needs canvas/layout/workers jsdom can't provide; stub the loader so
// MonacoEditor mounts a no-op editor. The LSP attach is also stubbed so the
// status indicator never tries to talk to a real language server.
vi.mock('$lib/monaco', () => ({
  loadMonaco: () =>
    Promise.resolve({
      editor: {
        create: (_el: HTMLElement, opts: any) => ({
          getValue: () => opts.value ?? '',
          setValue: (v: string) => { opts.value = v; },
          onDidChangeModelContent: () => ({ dispose() {} }),
          onKeyDown: () => {},
          updateOptions: () => {},
          addCommand: () => {},
          focus: () => {},
          dispose: () => {}
        }),
        setTheme: () => {},
        defineTheme: () => {}
      },
      KeyMod: { CtrlCmd: 2048 },
      KeyCode: { Enter: 3 }
    }),
  lerdThemeName: () => 'lerd-dark',
  applyEditorAccent: () => {}
}));

vi.mock('$lib/lsp', () => ({
  attachPhpLsp: () => ({ dispose() {} })
}));

vi.mock('$stores/sites', async () => {
  const actual = await vi.importActual<typeof import('$stores/sites')>('$stores/sites');
  return {
    ...actual,
    runTinker: vi.fn().mockResolvedValue({ stdout: '', stderr: '', error: null, mode: 'php', duration_ms: 1 }),
    fetchTinkerSnippets: vi.fn().mockResolvedValue([]),
    saveTinkerSnippet: vi.fn().mockResolvedValue({ ok: true, snippets: [] }),
    deleteTinkerSnippet: vi.fn().mockResolvedValue({ ok: true, snippets: [] })
  };
});

import { fetchTinkerSnippets, runTinker, saveTinkerSnippet, deleteTinkerSnippet, type TinkerSnippet } from '$stores/sites';

const site = { domain: 'app.test', is_laravel: false } as unknown as Site;

async function tick() {
  await new Promise((r) => setTimeout(r, 0));
}

beforeEach(() => {
  localStorage.clear();
  // The snippet list is fetched at mount and again on every menu open, so
  // per-test data must persist across calls (mockResolvedValue, not Once).
  vi.mocked(fetchTinkerSnippets).mockResolvedValue([]);
  vi.mocked(saveTinkerSnippet).mockClear().mockResolvedValue({ ok: true, snippets: [] });
  vi.mocked(deleteTinkerSnippet).mockClear().mockResolvedValue({ ok: true, snippets: [] });
});

describe('SiteTinkerTab split and full screen', () => {
  it('defaults to a horizontal split', () => {
    render(SiteTinkerTab, { props: { site } });
    // The split container carries data-splitdir for testability.
    const split = document.querySelector('[data-splitdir]');
    expect(split?.getAttribute('data-splitdir')).toBe('horizontal');
  });

  it('flips the split direction when the toggle is clicked', async () => {
    const { getByLabelText } = render(SiteTinkerTab, { props: { site } });
    // While horizontal, the toggle advertises the stacked (vertical) option.
    const toggle = getByLabelText('Split stacked');
    await fireEvent.click(toggle);
    expect(document.querySelector('[data-splitdir]')?.getAttribute('data-splitdir')).toBe('vertical');
  });

  it('persists the split direction across remounts via localStorage', async () => {
    const r1 = render(SiteTinkerTab, { props: { site } });
    await fireEvent.click(r1.getByLabelText('Split stacked'));
    r1.unmount();
    const r2 = render(SiteTinkerTab, { props: { site } });
    expect(document.querySelector('[data-splitdir]')?.getAttribute('data-splitdir')).toBe('vertical');
  });

  it('enters full screen on the maximize button', async () => {
    const { getByLabelText, container } = render(SiteTinkerTab, { props: { site } });
    const root = container.firstElementChild as HTMLElement;
    expect(root.className).not.toContain('fixed');
    await fireEvent.click(getByLabelText('Enter full screen'));
    expect(root.className).toContain('fixed');
  });

  it('keeps the flex column while full screen so the panes fill the viewport', async () => {
    const { getByLabelText, container } = render(SiteTinkerTab, { props: { site } });
    const root = container.firstElementChild as HTMLElement;
    await fireEvent.click(getByLabelText('Enter full screen'));
    for (const cls of ['flex', 'flex-col', 'min-h-0']) expect(root.classList).toContain(cls);
    const split = document.querySelector('[data-splitdir]') as HTMLElement;
    expect(split.classList).toContain('flex-1');
  });

  it('names the site only while full screen', async () => {
    const { getByLabelText, queryByText, getByText } = render(SiteTinkerTab, { props: { site } });
    expect(queryByText('app.test')).not.toBeInTheDocument();
    await fireEvent.click(getByLabelText('Enter full screen'));
    expect(getByText('app.test')).toBeInTheDocument();
  });

  it('names the worktree branch alongside its domain while full screen', async () => {
    const wt = {
      domain: 'app.test',
      is_laravel: false,
      worktrees: [{ branch: 'feature/x', domain: 'feature-x.app.test' }]
    } as unknown as Site;
    const { getByLabelText, getByText } = render(SiteTinkerTab, { props: { site: wt, branch: 'feature/x' } });
    await fireEvent.click(getByLabelText('Enter full screen'));
    expect(getByText('feature-x.app.test')).toBeInTheDocument();
    expect(getByText('feature/x')).toBeInTheDocument();
  });

  it('exits full screen on Escape', async () => {
    const { getByLabelText, container } = render(SiteTinkerTab, { props: { site } });
    const root = container.firstElementChild as HTMLElement;
    await fireEvent.click(getByLabelText('Enter full screen'));
    expect(root.className).toContain('fixed');
    await fireEvent.keyDown(window, { key: 'Escape' });
    expect(root.className).not.toContain('fixed');
  });

  it('swaps the maximize button to a minimize button while full screen', async () => {
    const { getByLabelText, queryByLabelText } = render(SiteTinkerTab, { props: { site } });
    await fireEvent.click(getByLabelText('Enter full screen'));
    expect(getByLabelText('Exit full screen (Esc)')).toBeInTheDocument();
    expect(queryByLabelText('Enter full screen')).not.toBeInTheDocument();
  });
});

describe('SiteTinkerTab resizable split', () => {
  // jsdom has no PointerEvent, so fireEvent builds a bare Event without coordinates.
  beforeEach(() => {
    if (!('PointerEvent' in window)) {
      (window as any).PointerEvent = class extends MouseEvent {
        pointerId: number;
        constructor(type: string, init: PointerEventInit = {}) { super(type, init); this.pointerId = init.pointerId ?? 0; }
      };
    }
  });
  function layout(split: HTMLElement) {
    split.getBoundingClientRect = () => ({ left: 0, top: 0, width: 1000, height: 600, right: 1000, bottom: 600, x: 0, y: 0, toJSON() {} });
  }
  const panes = (split: HTMLElement) => split.querySelectorAll<HTMLElement>(':scope > [data-pane]');

  it('resizes the panes side by side when the divider is dragged', async () => {
    const { getByRole } = render(SiteTinkerTab, { props: { site } });
    const split = document.querySelector('[data-splitdir]') as HTMLElement;
    layout(split);
    const divider = getByRole('separator');
    await fireEvent.pointerDown(divider, { clientX: 500, clientY: 300, pointerId: 1 });
    await fireEvent.pointerMove(divider, { clientX: 300, clientY: 300, pointerId: 1 });
    await fireEvent.pointerUp(divider, { pointerId: 1 });
    const [editor, output] = panes(split);
    expect(editor.style.flexGrow).toBe('0.3');
    expect(output.style.flexGrow).toBe('0.7');
    expect(localStorage.getItem('tinker:splitRatio')).toBe('0.3');
  });

  it('resizes top and bottom in the vertical split', async () => {
    localStorage.setItem('tinker:splitDir', 'vertical');
    const { getByRole } = render(SiteTinkerTab, { props: { site } });
    const split = document.querySelector('[data-splitdir]') as HTMLElement;
    layout(split);
    const divider = getByRole('separator');
    expect(divider.getAttribute('aria-orientation')).toBe('horizontal');
    await fireEvent.pointerDown(divider, { clientX: 500, clientY: 300, pointerId: 1 });
    await fireEvent.pointerMove(divider, { clientX: 500, clientY: 420, pointerId: 1 });
    expect(panes(split)[0].style.flexGrow).toBe('0.7');
  });

  it('never collapses a pane past the bounds', async () => {
    const { getByRole } = render(SiteTinkerTab, { props: { site } });
    const split = document.querySelector('[data-splitdir]') as HTMLElement;
    layout(split);
    const divider = getByRole('separator');
    await fireEvent.pointerDown(divider, { clientX: 500, clientY: 300, pointerId: 1 });
    await fireEvent.pointerMove(divider, { clientX: -50, clientY: 300, pointerId: 1 });
    expect(panes(split)[0].style.flexGrow).toBe('0.15');
  });

  it('ignores pointer moves without a drag in progress', async () => {
    const { getByRole } = render(SiteTinkerTab, { props: { site } });
    const split = document.querySelector('[data-splitdir]') as HTMLElement;
    layout(split);
    await fireEvent.pointerMove(getByRole('separator'), { clientX: 100, clientY: 300, pointerId: 1 });
    expect(panes(split)[0].style.flexGrow).toBe('0.5');
  });

  it('resizes from the keyboard along the split and resets on Enter', async () => {
    const { getByRole } = render(SiteTinkerTab, { props: { site } });
    const split = document.querySelector('[data-splitdir]') as HTMLElement;
    const divider = getByRole('separator');
    expect(divider.tabIndex).toBe(0);
    await fireEvent.keyDown(divider, { key: 'ArrowLeft' });
    expect(panes(split)[0].style.flexGrow).toBe('0.45');
    await fireEvent.keyDown(divider, { key: 'ArrowDown' });
    expect(panes(split)[0].style.flexGrow).toBe('0.45');
    await fireEvent.keyDown(divider, { key: 'Enter' });
    expect(panes(split)[0].style.flexGrow).toBe('0.5');
  });

  it('uses up and down in the vertical split', async () => {
    localStorage.setItem('tinker:splitDir', 'vertical');
    const { getByRole } = render(SiteTinkerTab, { props: { site } });
    const split = document.querySelector('[data-splitdir]') as HTMLElement;
    await fireEvent.keyDown(getByRole('separator'), { key: 'ArrowDown' });
    expect(panes(split)[0].style.flexGrow).toBe('0.55');
  });

  it('restores the stored ratio and resets to even on double click', async () => {
    localStorage.setItem('tinker:splitRatio', '0.25');
    const { getByRole } = render(SiteTinkerTab, { props: { site } });
    const split = document.querySelector('[data-splitdir]') as HTMLElement;
    expect(panes(split)[0].style.flexGrow).toBe('0.25');
    await fireEvent.dblClick(getByRole('separator'));
    expect(panes(split)[0].style.flexGrow).toBe('0.5');
  });
});

describe('SiteTinkerTab snippets menu', () => {
  const seedSnippet: TinkerSnippet = {
    name: 'seed.php',
    label: 'Seed demo data',
    source: 'project',
    content: 'Seeder::run();\n'
  };

  async function openMenu(getByLabelText: (t: string) => HTMLElement) {
    await fireEvent.click(getByLabelText('Snippets'));
    await tick();
    return document.querySelector('[data-testid="snippets-menu"]') as HTMLElement;
  }

  it('shows the empty state and disables saving while the editor is empty', async () => {
    const { getByLabelText, getByText } = render(SiteTinkerTab, { props: { site } });
    await tick();
    const menu = await openMenu(getByLabelText);
    expect(menu).not.toBeNull();
    expect(getByText('No snippets yet. Save the editor contents to reuse them here.')).toBeInTheDocument();
    expect((getByText('Save editor as snippet…').closest('button') as HTMLButtonElement).disabled).toBe(true);
  });

  it('loads a snippet straight into an empty editor without running it', async () => {
    vi.mocked(fetchTinkerSnippets).mockResolvedValue([seedSnippet]);
    const { getByLabelText, getByText } = render(SiteTinkerTab, { props: { site } });
    await tick();
    await openMenu(getByLabelText);
    expect(getByText('.lerd/tinker/snippets')).toBeInTheDocument();
    await fireEvent.click(getByText('Seed demo data'));
    await tick();
    // The draft-persisting $effect mirrors the editor value, so the
    // localStorage draft doubles as the "editor now holds it" assertion.
    expect(localStorage.getItem('tinker:app.test:draft')).toBe('Seeder::run();\n');
    expect(vi.mocked(runTinker)).not.toHaveBeenCalled();
  });

  it('asks before replacing a non-empty editor and loads only on confirm', async () => {
    localStorage.setItem('tinker:app.test:draft', 'echo "work in progress";');
    vi.mocked(fetchTinkerSnippets).mockResolvedValue([seedSnippet]);
    const { getByLabelText, getByText, getByRole } = render(SiteTinkerTab, { props: { site } });
    await tick();
    await openMenu(getByLabelText);
    await fireEvent.click(getByText('Seed demo data'));
    await tick();
    // Nothing replaced yet; the confirmation modal is up instead.
    expect(localStorage.getItem('tinker:app.test:draft')).toBe('echo "work in progress";');
    expect(getByRole('heading', { name: 'Load snippet' })).toBeInTheDocument();
    await fireEvent.click(getByText('Load'));
    await tick();
    expect(localStorage.getItem('tinker:app.test:draft')).toBe('Seeder::run();\n');
  });

  it('deletes a snippet only after its confirmation', async () => {
    vi.mocked(fetchTinkerSnippets).mockResolvedValue([seedSnippet]);
    const { getByLabelText, getByText, getByRole } = render(SiteTinkerTab, { props: { site } });
    await tick();
    await openMenu(getByLabelText);
    await fireEvent.click(getByLabelText('Delete snippet'));
    await tick();
    expect(vi.mocked(deleteTinkerSnippet)).not.toHaveBeenCalled();
    expect(getByRole('heading', { name: 'Delete snippet' })).toBeInTheDocument();
    await fireEvent.click(getByText('Delete'));
    await tick();
    expect(vi.mocked(deleteTinkerSnippet)).toHaveBeenCalledWith('app.test', { name: 'seed.php', source: 'project' }, '');
  });

  it('saves the editor contents as a named snippet', async () => {
    localStorage.setItem('tinker:app.test:draft', 'User::count();');
    const { getByLabelText, getByText } = render(SiteTinkerTab, { props: { site } });
    await tick();
    await openMenu(getByLabelText);
    await fireEvent.click(getByText('Save editor as snippet…'));
    await tick();
    const input = document.getElementById('snippet-name') as HTMLInputElement;
    await fireEvent.input(input, { target: { value: 'count-users' } });
    await fireEvent.click(getByText('Save'));
    await tick();
    expect(vi.mocked(saveTinkerSnippet)).toHaveBeenCalledWith(
      'app.test',
      { name: 'count-users', source: 'project', content: 'User::count();' },
      ''
    );
  });

  it('prefills the save dialog from the last loaded snippet, but not from tinkerwell', async () => {
    const globalSnippet: TinkerSnippet = { name: 'whoami.php', label: 'whoami', source: 'global', content: '1;' };
    const twSnippet: TinkerSnippet = { name: 'legacy.php', label: 'legacy', source: 'tinkerwell', content: '1;' };
    vi.mocked(fetchTinkerSnippets).mockResolvedValue([globalSnippet, twSnippet]);
    const { getByLabelText, getByText } = render(SiteTinkerTab, { props: { site } });
    await tick();

    await openMenu(getByLabelText);
    await fireEvent.click(getByText('whoami'));
    await tick();
    await openMenu(getByLabelText);
    await fireEvent.click(getByText('Save editor as snippet…'));
    await tick();
    let input = document.getElementById('snippet-name') as HTMLInputElement;
    expect(input.value).toBe('whoami');
    expect(getByText('All my sites')).toBeInTheDocument();
    await fireEvent.click(getByText('Cancel'));

    // Loading a tinkerwell snippet must not offer to "update" it: lerd never
    // writes into another tool's directory, so the dialog starts blank.
    await openMenu(getByLabelText);
    await fireEvent.click(getByText('legacy'));
    await tick();
    await openMenu(getByLabelText);
    await fireEvent.click(getByText('Save editor as snippet…'));
    await tick();
    input = document.getElementById('snippet-name') as HTMLInputElement;
    expect(input.value).toBe('');
  });

  // Escape belongs to the topmost layer: the confirmation takes it, full
  // screen only gets it once nothing is stacked on top.
  it('lets a modal on top take Escape without dropping out of full screen', async () => {
    vi.mocked(fetchTinkerSnippets).mockResolvedValue([seedSnippet]);
    const { getByLabelText, queryByRole, getByRole, container } = render(SiteTinkerTab, { props: { site } });
    await tick();
    await fireEvent.click(getByLabelText('Enter full screen'));
    const root = container.firstElementChild as HTMLElement;
    await openMenu(getByLabelText);
    await fireEvent.click(getByLabelText('Delete snippet'));
    await tick();
    expect(getByRole('heading', { name: 'Delete snippet' })).toBeInTheDocument();

    await fireEvent.keyDown(window, { key: 'Escape' });
    await tick();
    expect(queryByRole('heading', { name: 'Delete snippet' })).not.toBeInTheDocument();
    expect(root.className).toContain('fixed');

    await fireEvent.keyDown(window, { key: 'Escape' });
    expect(root.className).not.toContain('fixed');
  });

  it('keeps the save dialog open with the error when saving fails', async () => {
    localStorage.setItem('tinker:app.test:draft', 'User::count();');
    vi.mocked(saveTinkerSnippet).mockResolvedValue({ ok: false, error: 'writing snippet: disk full' });
    const { getByLabelText, getByText } = render(SiteTinkerTab, { props: { site } });
    await tick();
    await openMenu(getByLabelText);
    await fireEvent.click(getByText('Save editor as snippet…'));
    await tick();
    const input = document.getElementById('snippet-name') as HTMLInputElement;
    await fireEvent.input(input, { target: { value: 'count-users' } });
    await fireEvent.click(getByText('Save'));
    await tick();
    expect(getByText('writing snippet: disk full')).toBeInTheDocument();
    expect(document.getElementById('snippet-name')).not.toBeNull();
    // A retry is possible once the backend recovers.
    vi.mocked(saveTinkerSnippet).mockResolvedValue({ ok: true, snippets: [] });
    await fireEvent.click(getByText('Save'));
    await tick();
    expect(document.getElementById('snippet-name')).toBeNull();
  });
});

describe('SiteTinkerTab instances', () => {
  const withInstances = {
    domain: 'app.test',
    is_laravel: true,
    instances: [
      { name: 'eu', domain: 'eu.app.test' },
      { name: 'us', domain: 'us.app.test' }
    ]
  } as unknown as Site;

  it('runs against the first instance by default and against the one picked', async () => {
    localStorage.setItem('tinker:app.test:draft', 'User::count();');
    vi.mocked(runTinker).mockClear();
    const { getByTitle, getByLabelText, getByRole } = render(SiteTinkerTab, { props: { site: withInstances } });
    await tick();
    const picker = getByTitle('Instance the code runs against');
    expect(picker.textContent).toContain('eu');

    await fireEvent.click(getByLabelText('Run'));
    await tick();
    expect(vi.mocked(runTinker)).toHaveBeenLastCalledWith('app.test', 'User::count();', '', 'eu');

    await fireEvent.click(picker);
    await fireEvent.click(getByRole('option', { name: /us/ }));
    await fireEvent.click(getByLabelText('Run'));
    await tick();
    expect(vi.mocked(runTinker)).toHaveBeenLastCalledWith('app.test', 'User::count();', '', 'us');
  });

  it('offers no instance choice on a site without instances', () => {
    const { queryByTitle } = render(SiteTinkerTab, { props: { site } });
    expect(queryByTitle('Instance the code runs against')).toBeNull();
  });
});
