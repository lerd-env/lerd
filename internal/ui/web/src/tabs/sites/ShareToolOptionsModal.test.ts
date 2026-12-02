import { render, screen, fireEvent } from '@testing-library/svelte';
import { it, expect, vi } from 'vitest';
import ShareToolOptionsModal from './ShareToolOptionsModal.svelte';

// A plugin's option can be a password where spaces count, so the form saves
// what was typed and an untouched value with spaces is not a change.
it('saves values with their spaces and leaves an untouched one alone', async () => {
  const onsubmit = vi.fn();
  render(ShareToolOptionsModal, {
    props: {
      open: true,
      label: 'Relay',
      options: [
        { key: 'route', label: 'Route', type: 'text', value: ' shop ', set: true },
        { key: 'token', label: 'Token', type: 'secret', set: false }
      ],
      onclose: () => {},
      onsubmit
    }
  });
  await fireEvent.input(screen.getByTestId('share-option-token'), { target: { value: ' pass word ' } });
  await fireEvent.click(screen.getByText('Save'));
  expect(onsubmit).toHaveBeenCalledWith({ token: ' pass word ' });
});
