import { render, screen } from '@testing-library/svelte';
import { describe, it, expect } from 'vitest';

import PhpVersionRow from './PhpVersionRow.svelte';
import { PRERELEASE_LABEL } from '$stores/phpVersions';

const base = {
  version: '8.4',
  patch: '8.4.12',
  running: true,
  isDefault: false,
  selected: false,
  onselect: () => {}
};

describe('PhpVersionRow', () => {
  it('flags a version whose base image was republished', () => {
    render(PhpVersionRow, { props: { ...base, updateAvailable: true } });
    expect(screen.getByLabelText('Base image updated')).toBeInTheDocument();
    expect(screen.getByRole('button').title).toContain('Rebuild to pick it up');
  });

  it('marks a prerelease version so it is not set as a default by mistake', () => {
    render(PhpVersionRow, { props: { ...base, version: '8.6', patch: '8.6.0beta2', prerelease: true } });
    expect(screen.getByText('beta')).toBeInTheDocument();
    // The build string is too wide to sit beside the mark, so only the tooltip carries it.
    expect(screen.getByText('PHP 8.6')).toBeInTheDocument();
    expect(screen.queryByText('8.6.0beta2')).toBeNull();
    expect(screen.getByRole('button').title).toContain('8.6.0beta2');
    expect(screen.getByRole('button').title).toContain('beta');
  });

  // The stage moves through alpha, beta and RC without a lerd release, so the
  // mark reads it from the build the image actually carries.
  it('names the stage of the installed prerelease build', () => {
    render(PhpVersionRow, { props: { ...base, version: '8.6', patch: '8.6.0RC1', prerelease: true } });
    expect(screen.getByText('RC')).toBeInTheDocument();
    expect(screen.queryByText('beta')).toBeNull();
    expect(screen.getByRole('button').title).toContain('RC');
  });

  it('falls back to a generic prerelease mark until the build is probed', () => {
    render(PhpVersionRow, { props: { ...base, version: '8.6', patch: '', prerelease: true } });
    expect(screen.getByText(PRERELEASE_LABEL)).toBeInTheDocument();
  });

  it('stays quiet when the image is on the current base', () => {
    render(PhpVersionRow, { props: base });
    expect(screen.queryByLabelText('Base image updated')).not.toBeInTheDocument();
  });

  // Running or stopped is a dot, the same place every runtime's row puts its state.
  it('shows running or stopped as a dot', () => {
    const { rerender } = render(PhpVersionRow, { props: base });
    expect(screen.getByLabelText('Running')).toBeInTheDocument();
    rerender({ ...base, running: false });
    expect(screen.getByLabelText('Stopped')).toBeInTheDocument();
  });
});
