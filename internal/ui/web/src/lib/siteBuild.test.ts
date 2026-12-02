import { describe, it, expect, vi, afterEach } from 'vitest';
import { watchSiteBuild, buildActive } from './siteBuild';

const apiJson = vi.fn();
vi.mock('$lib/api', () => ({ apiJson: (...a: unknown[]) => apiJson(...a) }));

afterEach(() => {
  apiJson.mockReset();
  vi.useRealTimers();
});

describe('watchSiteBuild', () => {
  it('asks once and stops for a site whose framework does not build', async () => {
    vi.useFakeTimers();
    apiJson.mockResolvedValue({ enabled: false, state: '', built: false, lines: [] });
    watchSiteBuild('rs.test', '', () => {});
    await vi.advanceTimersByTimeAsync(10000);
    expect(apiJson).toHaveBeenCalledTimes(1);
  });

  it('keeps asking while the framework builds, until stopped', async () => {
    vi.useFakeTimers();
    apiJson.mockResolvedValue({ enabled: true, state: 'built', built: true, lines: [] });
    const seen: unknown[] = [];
    const stop = watchSiteBuild('rs.test', '', (b) => seen.push(b));
    await vi.advanceTimersByTimeAsync(4100);
    expect(apiJson.mock.calls.length).toBeGreaterThanOrEqual(3);
    stop();
    const calls = apiJson.mock.calls.length;
    await vi.advanceTimersByTimeAsync(6000);
    expect(apiJson.mock.calls.length).toBe(calls);
    expect(seen.length).toBeGreaterThanOrEqual(3);
  });

  it('follows the selected worktree', async () => {
    apiJson.mockResolvedValue({ enabled: false, state: '', built: false, lines: [] });
    watchSiteBuild('rs.test', 'feature/x', () => {});
    await vi.waitFor(() => expect(apiJson).toHaveBeenCalledWith('/api/sites/rs.test/build?branch=feature%2Fx'));
  });
});

describe('buildActive', () => {
  it('is true only while building or after a failure', () => {
    expect(buildActive({ enabled: true, state: 'building', built: false, lines: [] })).toBe(true);
    expect(buildActive({ enabled: true, state: 'failed', built: true, lines: [] })).toBe(true);
    expect(buildActive({ enabled: true, state: 'built', built: true, lines: [] })).toBe(false);
    expect(buildActive(null)).toBe(false);
  });
});
