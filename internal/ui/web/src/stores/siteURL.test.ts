import { describe, it, expect, vi, afterEach } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/svelte';
import { openSiteInBrowser, siteURL, type Site } from './sites';
import DomainMorePill from '../tabs/sites/DomainMorePill.svelte';

const moved = { name: 'shop', domain: 'shop.test', domains: ['shop.test', 'alt.test'], tls: true, url_port: 18443 } as Site;

describe('siteURL', () => {
  it('names a port only when nginx is off the default one', () => {
    expect(siteURL({ tls: true }, 'shop.test')).toBe('https://shop.test');
    expect(siteURL({ tls: false }, 'shop.test')).toBe('http://shop.test');
    expect(siteURL(moved, 'shop.test')).toBe('https://shop.test:18443');
    expect(siteURL({ tls: false, url_port: 18080 }, 'feat.shop.test')).toBe('http://feat.shop.test:18080');
  });
});

describe('links to a site on a moved port', () => {
  afterEach(() => vi.restoreAllMocks());

  it('opens there, unless a share URL is given', () => {
    const open = vi.spyOn(window, 'open').mockReturnValue(null);
    openSiteInBrowser(moved);
    expect(open).toHaveBeenLastCalledWith('https://shop.test:18443', '_blank', 'noopener');
    openSiteInBrowser(moved, '', 'http://192.168.1.5:9100');
    expect(open).toHaveBeenLastCalledWith('http://192.168.1.5:9100', '_blank', 'noopener');
  });

  it('lists its other domains there', async () => {
    render(DomainMorePill, { site: moved });
    await fireEvent.mouseEnter(screen.getByRole('tooltip'));
    expect(screen.getByRole('link', { name: 'alt.test' }).getAttribute('href')).toBe('https://alt.test:18443');
  });
});
