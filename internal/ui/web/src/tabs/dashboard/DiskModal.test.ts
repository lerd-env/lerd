import { render } from '@testing-library/svelte';
import { describe, it, expect, vi, afterEach } from 'vitest';
import { tick } from 'svelte';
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

// jsdom has no scrollIntoView, so a test that stubs it puts back whatever was
// there, or nothing, rather than leaving the stub for the tests after it.
const scrollDescriptor = Object.getOwnPropertyDescriptor(Element.prototype, 'scrollIntoView');
function stubScroll() {
  const fn = vi.fn();
  Object.defineProperty(Element.prototype, 'scrollIntoView', { value: fn, configurable: true, writable: true });
  return fn;
}

describe('DiskModal', () => {
  afterEach(() => {
    if (scrollDescriptor) Object.defineProperty(Element.prototype, 'scrollIntoView', scrollDescriptor);
    else delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView;
  });

  // One place for disk: what lerd holds and what a cleanup takes back sit
  // together, so seeing one no longer means closing the other.
  it('lists lerd images and what a cleanup reclaims in one dialog', () => {
    const { getAllByRole, getByText, getAllByText } = render(DiskModal, { props: props([img()]) });
    expect(getAllByRole('dialog')).toHaveLength(1);
    expect(getByText('Disk used by Lerd')).toBeTruthy();
    expect(getByText('lerd-php84-fpm:local')).toBeTruthy();
    expect(getByText('in use')).toBeTruthy();
    expect(getByText('idle')).toBeTruthy();
    expect(getByText('Reclaim disk')).toBeTruthy();
    expect(getAllByText('docker.io/library/mysql:8.0')).toHaveLength(2);
    expect(getByText('Reclaim')).toBeTruthy();
  });

  // An idle image listed above but missing below reads as a bug without the
  // line saying a cleanup only takes the ones nothing lerd manages still names.
  it('says how an idle image relates to what a cleanup takes', () => {
    const { getByText } = render(DiskModal, { props: props([img()]) });
    expect(getByText(/A cleanup takes an idle image only once nothing lerd manages still names it/)).toBeTruthy();
  });

  it('leaves out the reclaim section and its button when there is nothing to reclaim', () => {
    const { getByText, queryByText } = render(DiskModal, { props: props([]) });
    expect(getByText('lerd-php84-fpm:local')).toBeTruthy();
    expect(queryByText('Reclaim disk')).toBeNull();
    expect(queryByText('Reclaim')).toBeNull();
    expect(queryByText(/A cleanup takes an idle image/)).toBeNull();
  });

  // Clean up on the card opens the same dialog, so it lands on the reclaim
  // section rather than leaving it below the image list.
  it('scrolls to the reclaim section when opened there', async () => {
    const scrolled = stubScroll();
    const { getByText } = render(DiskModal, { props: props([img()], { section: 'reclaim' }) });
    await tick();
    expect(scrolled).toHaveBeenCalledTimes(1);
    expect(scrolled.mock.contexts[0]).toBe(getByText('Reclaim disk').closest('section'));
  });

  it('stays at the top when opened from the disk figure', async () => {
    const scrolled = stubScroll();
    render(DiskModal, { props: props([img()], { section: 'used' }) });
    await tick();
    expect(scrolled).not.toHaveBeenCalled();
  });

  it('leaves no scrollIntoView stub behind for the next test', () => {
    expect(Object.getOwnPropertyDescriptor(Element.prototype, 'scrollIntoView')).toEqual(scrollDescriptor);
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
      props: props([
        img(),
        img({ id: 'docker.io/library/golang:1.25', desc: 'unused image', owner: 'other', bytes: 900 }),
        img({ id: 'docker.io/library/php:8.4-cli', desc: 'unused image', owner: 'other', bytes: 500 })
      ])
    });
    expect(getByText('Lerd images (1)')).toBeTruthy();
    expect(getByText('Other images (2)')).toBeTruthy();
  });

  it('omits an owner group with nothing in it', () => {
    const { queryByText } = render(DiskModal, { props: props([img()]) });
    expect(queryByText('Other images (0)')).toBeNull();
  });

  // Two stranded build bases both read "unused image", so the ref is the only
  // thing that tells the user which image is about to go.
  it('lists each reclaimable image by its ref, not only its description', () => {
    const { getByText } = render(DiskModal, {
      props: props([img({ id: 'docker.io/library/golang:1.25', desc: 'unused image', owner: 'other' })])
    });
    expect(getByText('docker.io/library/golang:1.25')).toBeTruthy();
  });
});
