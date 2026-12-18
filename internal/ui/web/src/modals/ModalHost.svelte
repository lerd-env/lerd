<script lang="ts">
  import { modal } from '$stores/modals';
  import DomainModal from './DomainModal.svelte';
  import BrowserLogsModal from './BrowserLogsModal.svelte';
  import GroupModal from './GroupModal.svelte';
  import SiteWizardModal from './SiteWizardModal.svelte';
  import PresetModal from './PresetModal.svelte';
  import ExternalDbModal from './ExternalDbModal.svelte';
  import RemoteControlModal from './RemoteControlModal.svelte';
  import LANProgressModal from './LANProgressModal.svelte';
  import AddWorktreeModal from './AddWorktreeModal.svelte';
  import SwitchBranchModal from './SwitchBranchModal.svelte';
  import PullModal from './PullModal.svelte';
  import GitDiffModal from './GitDiffModal.svelte';
  import RemoveWorktreeModal from './RemoveWorktreeModal.svelte';
  import AddPhpModal from './AddPhpModal.svelte';
  import RebuildPhpModal from './RebuildPhpModal.svelte';
  import ConfirmEnvSaveModal from './ConfirmEnvSaveModal.svelte';
  import ConfirmEnvRestoreModal from './ConfirmEnvRestoreModal.svelte';
  import EnvOverridesModal from './EnvOverridesModal.svelte';
  import EnvProposeModal from './EnvProposeModal.svelte';
  import EnvDuplicatesModal from './EnvDuplicatesModal.svelte';
  import ConfirmNginxSaveModal from './ConfirmNginxSaveModal.svelte';
  import ConfirmNginxRestoreModal from './ConfirmNginxRestoreModal.svelte';
  import ConfirmNginxResetModal from './ConfirmNginxResetModal.svelte';
  import ConfirmNginxGlobalSaveModal from './ConfirmNginxGlobalSaveModal.svelte';
  import ConfirmNginxGlobalRestoreModal from './ConfirmNginxGlobalRestoreModal.svelte';
  import ConfirmNginxGlobalResetModal from './ConfirmNginxGlobalResetModal.svelte';
  import ConfirmPhpIniSaveModal from './ConfirmPhpIniSaveModal.svelte';
  import ConfirmPhpIniRestoreModal from './ConfirmPhpIniRestoreModal.svelte';
  import ConfirmPhpIniResetModal from './ConfirmPhpIniResetModal.svelte';
  import ConfirmPhpRemoveModal from './ConfirmPhpRemoveModal.svelte';
  import ConfirmWorkspaceDeleteModal from './ConfirmWorkspaceDeleteModal.svelte';
  import ConfirmTuningSaveModal from './ConfirmTuningSaveModal.svelte';
  import ConfirmTuningRestoreModal from './ConfirmTuningRestoreModal.svelte';
  import ConfirmTuningResetModal from './ConfirmTuningResetModal.svelte';
  import ConfirmSiteUnlinkModal from './ConfirmSiteUnlinkModal.svelte';
  import ConfirmSiteServiceRemoveModal from './ConfirmSiteServiceRemoveModal.svelte';
  import ConfirmServiceInstallModal from './ConfirmServiceInstallModal.svelte';
  import SiteServiceAddModal from './SiteServiceAddModal.svelte';
  import SiteServiceLinkModal from './SiteServiceLinkModal.svelte';
  import ChangelogModal from './ChangelogModal.svelte';
  import ErrorModal from './ErrorModal.svelte';
  import ConfirmDownloadModal from './ConfirmDownloadModal.svelte';
</script>

{#if $modal.kind === 'domain' && $modal.site}
  <DomainModal site={$modal.site} />
{:else if $modal.kind === 'browserLogs' && $modal.browserLogsSite}
  <BrowserLogsModal site={$modal.browserLogsSite} />
{:else if $modal.kind === 'group' && $modal.site}
  <GroupModal site={$modal.site} />
{:else if $modal.kind === 'link'}
  <SiteWizardModal />
{:else if $modal.kind === 'preset'}
  <PresetModal />
{:else if $modal.kind === 'externalDb'}
  <ExternalDbModal />
{:else if $modal.kind === 'remoteControl'}
  <RemoteControlModal />
{:else if $modal.kind === 'lanProgress'}
  <LANProgressModal />
{:else if $modal.kind === 'worktreeAdd' && $modal.site}
  <AddWorktreeModal site={$modal.site} />
{:else if $modal.kind === 'branchSwitch' && $modal.site}
  <SwitchBranchModal site={$modal.site} />
{:else if $modal.kind === 'gitPull' && $modal.pull}
  <PullModal domain={$modal.pull.domain} branch={$modal.pull.branch} branchLabel={$modal.pull.label} path={$modal.pull.path} onDone={$modal.onSuccess} />
{:else if $modal.kind === 'gitDiff' && $modal.gitDiff}
  <GitDiffModal domain={$modal.gitDiff.domain} path={$modal.gitDiff.path} branch={$modal.gitDiff.branch} />
{:else if $modal.kind === 'worktreeRemove' && $modal.site && $modal.branch}
  <RemoveWorktreeModal site={$modal.site} branch={$modal.branch} />
{:else if $modal.kind === 'phpAdd'}
  <AddPhpModal />
{:else if $modal.kind === 'phpRebuild' && $modal.phpRebuild}
  <RebuildPhpModal version={$modal.phpRebuild.version} />
{:else if $modal.kind === 'envSave' && $modal.envSave}
  <ConfirmEnvSaveModal />
{:else if $modal.kind === 'envRestore' && $modal.envRestore}
  <ConfirmEnvRestoreModal />
{:else if $modal.kind === 'envPropose' && $modal.envPropose}
  <EnvProposeModal />
{:else if $modal.kind === 'envOverrides' && $modal.site}
  <EnvOverridesModal />
{:else if $modal.kind === 'envDuplicates' && $modal.envDuplicates}
  <EnvDuplicatesModal />
{:else if $modal.kind === 'nginxSave' && $modal.nginxSave}
  <ConfirmNginxSaveModal />
{:else if $modal.kind === 'nginxRestore' && $modal.nginxRestore}
  <ConfirmNginxRestoreModal />
{:else if $modal.kind === 'nginxReset' && $modal.nginxReset}
  <ConfirmNginxResetModal />
{:else if $modal.kind === 'nginxGlobalSave' && $modal.nginxGlobalSave}
  <ConfirmNginxGlobalSaveModal />
{:else if $modal.kind === 'nginxGlobalRestore' && $modal.nginxGlobalRestore}
  <ConfirmNginxGlobalRestoreModal />
{:else if $modal.kind === 'nginxGlobalReset' && $modal.nginxGlobalReset}
  <ConfirmNginxGlobalResetModal />
{:else if $modal.kind === 'phpIniSave' && $modal.phpIniSave}
  <ConfirmPhpIniSaveModal />
{:else if $modal.kind === 'phpIniRestore' && $modal.phpIniRestore}
  <ConfirmPhpIniRestoreModal />
{:else if $modal.kind === 'phpIniReset' && $modal.phpIniReset}
  <ConfirmPhpIniResetModal />
{:else if $modal.kind === 'phpRemove' && $modal.phpRemove}
  <ConfirmPhpRemoveModal />
{:else if $modal.kind === 'tuningSave' && $modal.tuningSave}
  <ConfirmTuningSaveModal />
{:else if $modal.kind === 'tuningRestore' && $modal.tuningRestore}
  <ConfirmTuningRestoreModal />
{:else if $modal.kind === 'tuningReset' && $modal.tuningReset}
  <ConfirmTuningResetModal />
{:else if $modal.kind === 'workspaceDelete' && $modal.workspaceDelete}
  <ConfirmWorkspaceDeleteModal />
{:else if $modal.kind === 'siteUnlink' && $modal.siteUnlink}
  <ConfirmSiteUnlinkModal />
{:else if $modal.kind === 'siteServiceRemove' && $modal.siteServiceRemove}
  <ConfirmSiteServiceRemoveModal />
{:else if $modal.kind === 'siteServiceLink' && $modal.siteServiceLink}
  <SiteServiceLinkModal />
{:else if $modal.kind === 'siteServiceAdd' && $modal.siteServiceAdd}
  <SiteServiceAddModal />
{:else if $modal.kind === 'serviceInstall' && $modal.serviceInstall}
  <ConfirmServiceInstallModal />
{:else if $modal.kind === 'changelog'}
  <ChangelogModal />
{:else if $modal.kind === 'error' && $modal.error}
  <ErrorModal />
{/if}

<!-- Always mounted: a download confirmation can be raised on top of whichever
     modal started the operation, so it is not part of the single-slot chain. -->
<ConfirmDownloadModal />
