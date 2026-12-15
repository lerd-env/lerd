import { apiJson } from '$lib/api';
import { streamSteps } from '$lib/streamSteps';
import type { Site } from './sites';
import { m } from '../paraglide/messages.js';

// One app a project's root .lerd.yaml lists. values come only with full access.
export interface ProjectApp {
  name: string;
  site: string;
  path: string;
  entry?: boolean;
  values?: Record<string, string>;
  local?: boolean;
}

export interface Project {
  project: string;
  root: string;
  apps: ProjectApp[];
  error?: string;
}

export function loadProject(site: Site): Promise<Project> {
  return apiJson<Project>(`/api/sites/${encodeURIComponent(site.domain)}/project`);
}

type Result = { ok: boolean; error?: string };

// Each change writes the root .lerd.yaml and runs lerd link there, streaming
// its lines to onLine, as Manage Domains' instance add does.
async function edit(site: Site, action: string, query: string, onLine: (line: string) => void, body?: unknown): Promise<Result> {
  let result: Result = { ok: false, error: m.common_requestFailed() };
  try {
    await streamSteps(
      `/api/sites/${encodeURIComponent(site.domain)}/project:${action}?${query}`,
      (ev) => {
        if (ev.done) result = { ok: Boolean(ev.ok), error: ev.error };
        else if (ev.line) onLine(ev.line);
      },
      body
    );
  } catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : m.common_requestFailed() };
  }
  return result;
}

const q = (params: Record<string, string>) => new URLSearchParams(params).toString();

export const addProjectApp = (site: Site, name: string, path: string, onLine: (line: string) => void) =>
  edit(site, 'app-add', q({ name, path }), onLine);
export const removeProjectApp = (site: Site, name: string, onLine: (line: string) => void) =>
  edit(site, 'app-remove', q({ name }), onLine);
export const setProjectEntry = (site: Site, name: string, onLine: (line: string) => void) =>
  edit(site, 'entry', q({ name }), onLine);
export const setProjectValues = (site: Site, name: string, values: Record<string, string>, onLine: (line: string) => void) =>
  edit(site, 'values', q({ name }), onLine, { values });
