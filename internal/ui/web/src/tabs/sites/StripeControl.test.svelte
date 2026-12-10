<script lang="ts">
  import StripeControl from './StripeControl.svelte';
  import { stripeSettings, type Site, type StripeSettings } from '$stores/sites';

  interface Props {
    running?: boolean;
    loading?: boolean;
    site?: Partial<Site>;
    onToggle?: () => void;
    onSaveConfig?: (settings: StripeSettings) => Promise<{ ok: boolean; error?: string }>;
  }
  let {
    running = false,
    loading = false,
    site = {},
    onToggle = () => {},
    onSaveConfig = async () => ({ ok: true })
  }: Props = $props();
</script>

<StripeControl {running} {loading} settings={stripeSettings(site as Site)} {onToggle} {onSaveConfig} />
