import { render, fireEvent } from '@testing-library/svelte';
import { describe, it, expect, beforeEach } from 'vitest';
import { get } from 'svelte/store';
import NotificationCenter from './NotificationCenter.svelte';
import { notificationHistory, unreadNotifications, type NotificationRecord } from '$lib/notify';

function rec(over: Partial<NotificationRecord> = {}): NotificationRecord {
  return {
    id: 1,
    kind: 'op_failed',
    title: 'Migrate failed: mariadb-11-4',
    body: 'exit 127',
    url: '#services/mariadb-11-4',
    failed: true,
    at: Date.now(),
    read: false,
    ...over
  };
}

describe('NotificationCenter', () => {
  beforeEach(() => {
    notificationHistory.set([]);
  });

  it('badges the unread count and clears it when the panel is opened', async () => {
    notificationHistory.set([rec(), rec({ id: 2, title: 'Update finished: mysql', failed: false })]);
    const { getByLabelText, getByText } = render(NotificationCenter);
    expect(get(unreadNotifications)).toBe(2);

    await fireEvent.click(getByLabelText('Notifications'));
    expect(getByText('Migrate failed: mariadb-11-4')).toBeInTheDocument();
    expect(get(unreadNotifications)).toBe(0);
  });

  // The app icon's badge carries this same count, so the bell shows it in full
  // rather than 9+, or the two would not read as one number.
  it('shows the full unread count, the one the app badge carries', () => {
    notificationHistory.set(Array.from({ length: 12 }, (_, i) => rec({ id: i + 1 })));
    const { getByText } = render(NotificationCenter);
    expect(getByText('12')).toBeInTheDocument();
  });

  it('marks which entries arrived since the panel was last opened', async () => {
    notificationHistory.set([
      rec({ id: 2, title: 'Update finished: mysql', failed: false }),
      rec({ id: 1, read: true })
    ]);
    const { getByLabelText, getAllByLabelText } = render(NotificationCenter);
    await fireEvent.click(getByLabelText('Notifications'));
    const marks = getAllByLabelText('New');
    expect(marks).toHaveLength(1);
    expect(marks[0].closest('li')?.textContent).toContain('Update finished: mysql');
  });

  it('drops the marker once the new entries have been seen', async () => {
    notificationHistory.set([rec()]);
    const { getByLabelText, queryAllByLabelText } = render(NotificationCenter);
    await fireEvent.click(getByLabelText('Notifications'));
    await fireEvent.click(getByLabelText('Notifications'));
    await fireEvent.click(getByLabelText('Notifications'));
    expect(queryAllByLabelText('New')).toHaveLength(0);
  });

  it('does not mark an entry new twice when it arrived while the panel was open', async () => {
    const { getByLabelText, queryAllByLabelText, findByText } = render(NotificationCenter);
    await fireEvent.click(getByLabelText('Notifications'));
    notificationHistory.set([rec()]);
    await findByText('Migrate failed: mariadb-11-4');
    expect(queryAllByLabelText('New')).toHaveLength(1);

    await fireEvent.keyDown(window, { key: 'Escape' });
    expect(get(unreadNotifications)).toBe(0);
    await fireEvent.click(getByLabelText('Notifications'));
    expect(queryAllByLabelText('New')).toHaveLength(0);
  });

  it('keeps a missed failure readable after the toast is gone', async () => {
    notificationHistory.set([rec()]);
    const { getByLabelText, getByText } = render(NotificationCenter);
    await fireEvent.click(getByLabelText('Notifications'));
    expect(getByText('exit 127')).toBeInTheDocument();
  });

  it('empties the list on clear', async () => {
    notificationHistory.set([rec()]);
    const { getByLabelText, getByText } = render(NotificationCenter);
    await fireEvent.click(getByLabelText('Notifications'));
    await fireEvent.click(getByText('Clear'));
    expect(get(notificationHistory)).toHaveLength(0);
  });
});

describe('NotificationCenter severity', () => {
  beforeEach(() => {
    notificationHistory.set([]);
  });

  it('marks a detected problem as a warning in the list', async () => {
    notificationHistory.set([
      rec({ kind: 'nplusone', title: 'Possible N+1 query on acme', failed: false })
    ]);
    const { getByLabelText } = render(NotificationCenter);
    await fireEvent.click(getByLabelText('Notifications'));
    expect(document.body.querySelector('.text-amber-500')).toBeTruthy();
  });
});
