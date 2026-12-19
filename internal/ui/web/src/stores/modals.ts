import { writable } from "svelte/store";
import type { Site, EnvProposeEntry, NginxScope } from "./sites";

export type ModalKind =
  | "domain"
  | "browserLogs"
  | "group"
  | "link"
  | "preset"
  | "externalDb"
  | "remoteControl"
  | "lanProgress"
  | "worktreeAdd"
  | "branchSwitch"
  | "gitPull"
  | "gitDiff"
  | "worktreeRemove"
  | "phpAdd"
  | "phpRebuild"
  | "envSave"
  | "envRestore"
  | "envPropose"
  | "envDuplicates"
  | "envOverrides"
  | "nginxSave"
  | "nginxRestore"
  | "nginxReset"
  | "nginxGlobalSave"
  | "nginxGlobalRestore"
  | "nginxGlobalReset"
  | "phpIniSave"
  | "phpIniRestore"
  | "phpIniReset"
  | "phpRemove"
  | "tuningSave"
  | "tuningRestore"
  | "tuningReset"
  | "workspaceDelete"
  | "siteUnlink"
  | "siteServiceRemove"
  | "siteServiceAdd"
  | "siteServiceLink"
  | "serviceInstall"
  | "changelog"
  | "error"
  | null;

export type LANAction = "expose" | "unexpose";

export interface EnvSaveTarget {
  domain: string;
  branch: string;
  file: string;
  content: string;
  original: string;
}

export interface EnvRestoreTarget {
  domain: string;
  branch: string;
  file: string;
  current: string;
  backupName: string;
  backup: string;
}

export interface EnvProposeTarget {
  file: string;
  entries: EnvProposeEntry[];
  /** Called with the keys the user ticked; the tab stages just those into the
   *  editor buffer for review before saving. */
  onAdd: (keys: string[]) => void;
}

/** A key an env file sets more than once, with every live occurrence. */
export interface EnvDuplicateEntry {
  key: string;
  occurrences: { line: number; value: string }[];
}

export interface EnvDuplicatesTarget {
  file: string;
  duplicates: EnvDuplicateEntry[];
  /** Called with the occurrence to keep per key; the tab drops the others from
   *  the editor buffer for review before saving. */
  onResolve: (choices: { key: string; line: number }[]) => void;
}

export interface NginxSaveTarget {
  domain: string;
  scope: NginxScope;
  content: string;
  original: string;
  /** True when the live override already exists on disk. When false, the
   *  save modal hides the "back up the current file first" checkbox since
   *  there's nothing on disk worth preserving. */
  exists: boolean;
}

export interface NginxRestoreTarget {
  domain: string;
  scope: NginxScope;
  current: string;
  backupName: string;
  backup: string;
}

export interface NginxResetTarget {
  domain: string;
  scope: NginxScope;
  path: string;
}

export interface NginxGlobalSaveTarget {
  content: string;
  original: string;
  exists: boolean;
}

export interface NginxGlobalRestoreTarget {
  current: string;
  backupName: string;
  backup: string;
}

export interface NginxGlobalResetTarget {
  path: string;
}

export interface PhpIniSaveTarget {
  version: string;
  // Human-readable scope for the confirm copy, e.g. "PHP 8.4" or "the shared
  // file (all versions)". The API still keys on `version`.
  label: string;
  content: string;
  original: string;
  exists: boolean;
}

export interface PhpIniRestoreTarget {
  version: string;
  label: string;
  current: string;
  backupName: string;
  backup: string;
}

export interface PhpIniResetTarget {
  version: string;
  label: string;
  path: string;
}

export interface PhpRebuildTarget {
  version: string;
}

export interface PhpRemoveTarget {
  version: string;
  siteCount: number;
}

export interface WorkspaceDeleteTarget {
  name: string;
  siteCount: number;
}

export interface SiteUnlinkTarget {
  domain: string;
}

export interface SiteServiceRemoveTarget {
  domain: string;
  name: string;
}

// A suggestion the site can answer with one of several presets or versions.
export interface SiteServiceAddTarget {
  domain: string;
  name: string;
}

export interface SiteServiceLinkTarget {
  domain: string;
}

export interface ServiceInstallTarget {
  name: string;
}

export interface TuningSaveTarget {
  name: string;
  content: string;
  original: string;
  /** True when the live override already exists on disk; the save
   *  modal hides the back-up-first checkbox when false because there
   *  is nothing on disk yet to protect. */
  exists: boolean;
}

export interface TuningRestoreTarget {
  name: string;
  current: string;
  backupName: string;
  backup: string;
}

export interface TuningResetTarget {
  name: string;
  path: string;
}

export interface ErrorTarget {
  message: string;
  /** Overrides the generic "Something went wrong" heading. */
  title?: string;
}

export interface ModalState {
  kind: ModalKind;
  site?: Site;
  browserLogsSite?: string;
  lanAction?: LANAction;
  onSuccess?: () => void;
  branch?: string;
  // The checkout to pull: '' for the site's main one, else a worktree's branch.
  pull?: { domain: string; branch: string; label: string; path: string };
  // path is the checkout's folder as git-status reported it.
  gitDiff?: { domain: string; path: string; branch: string };
  envSave?: EnvSaveTarget;
  envRestore?: EnvRestoreTarget;
  envPropose?: EnvProposeTarget;
  envDuplicates?: EnvDuplicatesTarget;
  nginxSave?: NginxSaveTarget;
  nginxRestore?: NginxRestoreTarget;
  nginxReset?: NginxResetTarget;
  nginxGlobalSave?: NginxGlobalSaveTarget;
  nginxGlobalRestore?: NginxGlobalRestoreTarget;
  nginxGlobalReset?: NginxGlobalResetTarget;
  phpIniSave?: PhpIniSaveTarget;
  phpIniRestore?: PhpIniRestoreTarget;
  phpIniReset?: PhpIniResetTarget;
  phpRebuild?: PhpRebuildTarget;
  phpRemove?: PhpRemoveTarget;
  tuningSave?: TuningSaveTarget;
  tuningRestore?: TuningRestoreTarget;
  tuningReset?: TuningResetTarget;
  workspaceDelete?: WorkspaceDeleteTarget;
  siteUnlink?: SiteUnlinkTarget;
  siteServiceRemove?: SiteServiceRemoveTarget;
  siteServiceAdd?: SiteServiceAddTarget;
  siteServiceLink?: SiteServiceLinkTarget;
  serviceInstall?: ServiceInstallTarget;
  error?: ErrorTarget;
}

export const modal = writable<ModalState>({ kind: null });

// The dashboard reports failures in a modal rather than a native alert(), which
// browsers block, style inconsistently, and freeze the page on.
export function openErrorModal(message: string, title?: string) {
  modal.set({ kind: "error", error: { message, title } });
}

export function openWorkspaceDeleteModal(target: WorkspaceDeleteTarget) {
  modal.set({ kind: "workspaceDelete", workspaceDelete: target });
}

export function openSiteUnlinkModal(target: SiteUnlinkTarget) {
  modal.set({ kind: "siteUnlink", siteUnlink: target });
}

export function openSiteServiceRemoveModal(target: SiteServiceRemoveTarget) {
  modal.set({ kind: "siteServiceRemove", siteServiceRemove: target });
}

export function openSiteServiceLinkModal(target: SiteServiceLinkTarget) {
  modal.set({ kind: "siteServiceLink", siteServiceLink: target });
}

export function openSiteServiceAddModal(target: SiteServiceAddTarget) {
  modal.set({ kind: "siteServiceAdd", siteServiceAdd: target });
}

export function openChangelogModal() {
  modal.set({ kind: "changelog" });
}

export function openServiceInstallModal(name: string) {
  modal.set({ kind: "serviceInstall", serviceInstall: { name } });
}

export function openDomainModal(site: Site) {
  modal.set({ kind: "domain", site });
}

export function openBrowserLogsModal(site: string) {
  modal.set({ kind: "browserLogs", browserLogsSite: site });
}

export function openGroupModal(site: Site) {
  modal.set({ kind: "group", site });
}

export function openLinkModal() {
  modal.set({ kind: "link" });
}

export function openExternalDbModal() {
  modal.set({ kind: "externalDb" });
}

export function openPresetModal() {
  modal.set({ kind: "preset" });
}

export function openRemoteControlModal(onSuccess?: () => void) {
  modal.set({ kind: "remoteControl", onSuccess });
}

export function openLANProgressModal(lanAction: LANAction) {
  modal.set({ kind: "lanProgress", lanAction });
}

export function openWorktreeAddModal(site: Site) {
  modal.set({ kind: "worktreeAdd", site });
}

export function openBranchSwitchModal(site: Site) {
  modal.set({ kind: "branchSwitch", site });
}

export function openPullModal(domain: string, branch: string, label: string, path: string, onDone: () => void) {
  modal.set({ kind: "gitPull", pull: { domain, branch, label, path }, onSuccess: onDone });
}

export function openGitDiffModal(domain: string, path: string, branch: string) {
  modal.set({ kind: "gitDiff", gitDiff: { domain, path, branch } });
}

export function openWorktreeRemoveModal(site: Site, branch: string) {
  modal.set({ kind: "worktreeRemove", site, branch });
}

export function openPhpAddModal() {
  modal.set({ kind: "phpAdd" });
}

export function openPhpRebuildModal(version: string) {
  modal.set({ kind: "phpRebuild", phpRebuild: { version } });
}

export function openEnvSaveModal(
  target: EnvSaveTarget,
  onSuccess?: () => void,
) {
  modal.set({ kind: "envSave", envSave: target, onSuccess });
}

// The site's env_overrides and its project values, edited in Monaco; onSuccess reloads the .env.
export function openEnvOverridesModal(site: Site, onSuccess?: () => void) {
  modal.set({ kind: "envOverrides", site, onSuccess });
}

export function openEnvRestoreModal(
  target: EnvRestoreTarget,
  onSuccess?: () => void,
) {
  modal.set({ kind: "envRestore", envRestore: target, onSuccess });
}

export function openEnvProposeModal(target: EnvProposeTarget) {
  modal.set({ kind: "envPropose", envPropose: target });
}

/** Set when a surface other than the env tab asks for the duplicate resolver:
 *  the doctor sends the user to the tab, and the tab opens the modal once its
 *  content has loaded, since only it holds the buffer the choices apply to. */
export const pendingEnvDuplicates = writable(false);

export function openEnvDuplicatesModal(target: EnvDuplicatesTarget) {
  modal.set({ kind: "envDuplicates", envDuplicates: target });
}

export function openNginxSaveModal(
  target: NginxSaveTarget,
  onSuccess?: () => void,
) {
  modal.set({ kind: "nginxSave", nginxSave: target, onSuccess });
}

export function openNginxRestoreModal(
  target: NginxRestoreTarget,
  onSuccess?: () => void,
) {
  modal.set({ kind: "nginxRestore", nginxRestore: target, onSuccess });
}

export function openNginxResetModal(
  target: NginxResetTarget,
  onSuccess?: () => void,
) {
  modal.set({ kind: "nginxReset", nginxReset: target, onSuccess });
}

export function openNginxGlobalSaveModal(
  target: NginxGlobalSaveTarget,
  onSuccess?: () => void,
) {
  modal.set({ kind: "nginxGlobalSave", nginxGlobalSave: target, onSuccess });
}

export function openNginxGlobalRestoreModal(
  target: NginxGlobalRestoreTarget,
  onSuccess?: () => void,
) {
  modal.set({
    kind: "nginxGlobalRestore",
    nginxGlobalRestore: target,
    onSuccess,
  });
}

export function openNginxGlobalResetModal(
  target: NginxGlobalResetTarget,
  onSuccess?: () => void,
) {
  modal.set({ kind: "nginxGlobalReset", nginxGlobalReset: target, onSuccess });
}

export function openPhpIniSaveModal(
  target: PhpIniSaveTarget,
  onSuccess?: () => void,
) {
  modal.set({ kind: "phpIniSave", phpIniSave: target, onSuccess });
}

export function openPhpIniRestoreModal(
  target: PhpIniRestoreTarget,
  onSuccess?: () => void,
) {
  modal.set({ kind: "phpIniRestore", phpIniRestore: target, onSuccess });
}

export function openPhpIniResetModal(
  target: PhpIniResetTarget,
  onSuccess?: () => void,
) {
  modal.set({ kind: "phpIniReset", phpIniReset: target, onSuccess });
}

export function openPhpRemoveModal(target: PhpRemoveTarget) {
  modal.set({ kind: "phpRemove", phpRemove: target });
}

export function openTuningSaveModal(
  target: TuningSaveTarget,
  onSuccess?: () => void,
) {
  modal.set({ kind: "tuningSave", tuningSave: target, onSuccess });
}

export function openTuningRestoreModal(
  target: TuningRestoreTarget,
  onSuccess?: () => void,
) {
  modal.set({ kind: "tuningRestore", tuningRestore: target, onSuccess });
}

export function openTuningResetModal(
  target: TuningResetTarget,
  onSuccess?: () => void,
) {
  modal.set({ kind: "tuningReset", tuningReset: target, onSuccess });
}

export function closeModal() {
  modal.set({ kind: null });
}
