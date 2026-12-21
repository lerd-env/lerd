// env_overrides edited as dotenv text: the same key rule the server applies (config.ValidEnvKey).
const keyPattern = /^[A-Za-z_][A-Za-z0-9_.]*$/;

export function formatOverrides(values: Record<string, string> | undefined): string {
  const keys = Object.keys(values ?? {}).sort();
  return keys.map((k) => `${k}=${values![k]}\n`).join('');
}

// error is the 1-based line that is not KEY=value.
export function parseOverrides(text: string): { values: Record<string, string> } | { error: number } {
  const values: Record<string, string> = {};
  const lines = text.split('\n');
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i].trim();
    if (!line || line.startsWith('#')) continue;
    const eq = line.indexOf('=');
    const key = eq < 0 ? '' : line.slice(0, eq).trim();
    if (!keyPattern.test(key)) return { error: i + 1 };
    values[key] = line.slice(eq + 1).trim();
  }
  return { values };
}
