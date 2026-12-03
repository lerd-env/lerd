import { render } from '@testing-library/svelte';
import { describe, it, expect } from 'vitest';
import SiteBuildTab from './SiteBuildTab.svelte';

const build = (state: string, built: boolean, lines: string[] = []) => ({ enabled: true, state, built, lines });

describe('SiteBuildTab', () => {
  it('shows the build output under the state it is in', () => {
    const { getByTestId } = render(SiteBuildTab, { build: build('building', false, ['   Compiling axum v0.8']) });
    expect(getByTestId('site-build').textContent).toMatch(/Compiling/);
    expect(getByTestId('site-build').textContent).toContain('Compiling axum v0.8');
  });

  it('names a rebuild, a failure and a finished build apart', () => {
    expect(render(SiteBuildTab, { build: build('building', true) }).getByTestId('site-build').textContent).toMatch(/Rebuilding/);
    expect(render(SiteBuildTab, { build: build('failed', true, ['error[E0425]']) }).getAllByTestId('site-build')[1].textContent).toMatch(/failed/i);
    expect(render(SiteBuildTab, { build: build('built', true, ['Finished']) }).getAllByTestId('site-build')[2].textContent).toMatch(/Last build/i);
  });
});
