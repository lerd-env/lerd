import { render, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, vi } from 'vitest';
import DiskModal from './DiskModal.svelte';
import type { DiskImage, UsedImage } from '$stores/disk';

function img(over: Partial<DiskImage> = {}): DiskImage {
  return { id: 'docker.io/library/mysql:8.0', desc: 'unused service image', owner: 'lerd', bytes: 100, ...over };
}

const used: UsedImage[] = [
  { ref: 'lerd-php84-fpm:local', in_use: true, bytes: 900 },
  { ref: 'docker.io/library/mysql:8.0', in_use: false, bytes: 100 }
];

function props(images: DiskImage[], over: Record<string, unknown> = {}) {
  return {
    open: true,
    usedImages: used,
    usedBytes: 1000,
    images,
    reclaimableBytes: images.reduce((n, i) => n + i.bytes, 0),
    onconfirm: () => {},
    onclose: () => {},
    ...over
  };
}

describe('DiskModal', () => {
  // Two tabs: what lerd holds, and what a cleanup takes back. The reclaim tab
  // carries the Reclaim button so it never sits under the usage list.
  it('splits usage and reclaim into two tabs', async () => {
    const { getAllByRole, getByRole, getByText, queryByText } = render(DiskModal, { props: props([img()]) });
    expect(getAllByRole('dialog')).toHaveLength(1);
    expect(getAllByRole('tab').map((t) => t.textContent)).toEqual(['Disk used by Lerd', 'Reclaim disk']);
    expect(getByText('lerd-php84-fpm:local')).toBeTruthy();
    expect(getByText('in use')).toBeTruthy();
    expect(queryByText('Reclaim')).toBeNull();
    await fireEvent.click(getByRole('tab', { name: 'Reclaim disk' }));
    expect(queryByText('lerd-php84-fpm:local')).toBeNull();
    expect(getByText('unused service image')).toBeTruthy();
    expect(getByText('Reclaim')).toBeTruthy();
  });

  // An idle image listed on one tab but missing on the other reads as a bug
  // without the line saying a cleanup only takes the ones nothing lerd names.
  it('says how an idle image relates to what a cleanup takes', () => {
    const { getByText } = render(DiskModal, { props: props([img()], { section: 'reclaim' }) });
    expect(getByText(/A cleanup takes an idle image only once nothing lerd manages still names it/)).toBeTruthy();
  });

  it('drops the tab bar and the button when there is nothing to reclaim', () => {
    const { getByText, queryByText, queryAllByRole } = render(DiskModal, { props: props([], { section: 'reclaim' }) });
    expect(queryAllByRole('tab')).toHaveLength(0);
    expect(getByText('lerd-php84-fpm:local')).toBeTruthy();
    expect(queryByText('Reclaim')).toBeNull();
  });

  // Clean up on the card opens the same dialog on the reclaim tab.
  it('opens on the reclaim tab when asked', () => {
    const { getByRole, getByText } = render(DiskModal, { props: props([img()], { section: 'reclaim' }) });
    expect(getByRole('tab', { name: 'Reclaim disk' }).getAttribute('aria-selected')).toBe('true');
    expect(getByText('Reclaim')).toBeTruthy();
  });

  it('moves between the tabs with the arrow, Home and End keys', async () => {
    const { getByRole } = render(DiskModal, { props: props([img()]) });
    const usage = getByRole('tab', { name: 'Disk used by Lerd' });
    const reclaim = getByRole('tab', { name: 'Reclaim disk' });
    expect([usage.tabIndex, reclaim.tabIndex]).toEqual([0, -1]);
    usage.focus();
    for (const [key, on] of [['ArrowRight', reclaim], ['ArrowLeft', usage], ['End', reclaim], ['Home', usage]] as const) {
      await fireEvent.keyDown(document.activeElement!, { key });
      expect(on.getAttribute('aria-selected')).toBe('true');
      expect(document.activeElement).toBe(on);
    }
    expect([usage.tabIndex, reclaim.tabIndex]).toEqual([0, -1]);
  });

  it('shows a refresh that failed in place of the lists, with Retry', () => {
    const { getByText, queryByText } = render(DiskModal, {
      props: props([img()], { stale: true, onretry: () => {} })
    });
    expect(getByText(/could not be refreshed/)).toBeTruthy();
    expect(getByText('Retry')).toBeTruthy();
    expect(queryByText('lerd-php84-fpm:local')).toBeNull();
    expect(queryByText('Reclaim')).toBeNull();
  });

  // The whole point of the owner split: a user deciding whether to press the
  // button needs to see what is lerd's own mess and what is their own.
  it('groups the reclaimable images by owner with a count each', () => {
    const { getByText } = render(DiskModal, {
      props: props(
        [
          img(),
          img({ id: 'docker.io/library/golang:1.25', desc: 'unused image', owner: 'other', bytes: 900 }),
          img({ id: 'docker.io/library/php:8.4-cli', desc: 'unused image', owner: 'other', bytes: 500 })
        ],
        { section: 'reclaim' }
      )
    });
    expect(getByText('Lerd images (1)')).toBeTruthy();
    expect(getByText('Other images (2)')).toBeTruthy();
  });

  it('omits an owner group with nothing in it', () => {
    const { queryByText } = render(DiskModal, { props: props([img()], { section: 'reclaim' }) });
    expect(queryByText('Other images (0)')).toBeNull();
  });

  // Two stranded build bases both read "unused image", so the ref is the only
  // thing that tells the user which image is about to go.
  it('lists each reclaimable image by its ref, not only its description', () => {
    const { getByText } = render(DiskModal, {
      props: props([img({ id: 'docker.io/library/golang:1.25', desc: 'unused image', owner: 'other' })], { section: 'reclaim' })
    });
    expect(getByText('docker.io/library/golang:1.25')).toBeTruthy();
  });

  // On Apple's runtime the Podman VM's disk is offered on its own, and removing
  // it asks twice since it cannot be undone.
  it('offers the Podman VM for removal and confirms before removing it', async () => {
    const onremovevm = vi.fn();
    const { getByRole, getByText } = render(DiskModal, {
      props: props([], { section: 'reclaim', podmanVMBytes: 33 * 1024 ** 3, onremovevm })
    });
    expect(getByText('Podman VM')).toBeTruthy();
    await fireEvent.click(getByRole('button', { name: 'Remove the Podman VM' }));
    expect(onremovevm).not.toHaveBeenCalled();
    await fireEvent.click(getByRole('button', { name: 'Yes, remove it' }));
    expect(onremovevm).toHaveBeenCalledOnce();
  });
});
