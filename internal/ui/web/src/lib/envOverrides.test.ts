import { describe, it, expect } from 'vitest';
import { formatOverrides, parseOverrides } from './envOverrides';

// The overrides modal edits env_overrides as dotenv text in Monaco.
describe('env overrides text', () => {
  it('writes the keys sorted, one KEY=value per line', () => {
    expect(formatOverrides({ WEB: '{{web.url}}', API_URL: 'https://x.test' })).toBe('API_URL=https://x.test\nWEB={{web.url}}\n');
    expect(formatOverrides(undefined)).toBe('');
  });

  it('reads it back, skipping blanks and comments and keeping = inside a value', () => {
    expect(parseOverrides('# api\nAPI_URL={{api.url}}\n\n  QUERY = a=b \n')).toEqual({ values: { API_URL: '{{api.url}}', QUERY: 'a=b' } });
    expect(parseOverrides('')).toEqual({ values: {} });
  });

  it('names the first line that is not KEY=value or has a bad key', () => {
    expect(parseOverrides('A=1\nnot a pair\n')).toEqual({ error: 2 });
    expect(parseOverrides('BAD KEY=1')).toEqual({ error: 1 });
    expect(parseOverrides('=1')).toEqual({ error: 1 });
  });
});
