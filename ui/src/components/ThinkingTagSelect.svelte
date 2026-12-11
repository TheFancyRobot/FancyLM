<script module lang="ts">
  export type ThinkingTagSettings = {
    available: boolean;
    enabled: boolean;
    defaultEnabled: boolean;
    override: boolean | null;
  };
</script>

<script lang="ts">
  let { value = $bindable(), settings, disabled = false }: {
    value: boolean | null;
    settings: ThinkingTagSettings;
    disabled?: boolean;
  } = $props();
</script>

<label class="grid gap-1.5 text-sm font-medium">
  Suppress stray thinking tags
  <select bind:value {disabled} class="min-w-0 rounded-md border border-input bg-background px-3 py-2 text-sm text-foreground">
    <option value={null}>Use configured setting ({settings.defaultEnabled ? "on" : "off"})</option>
    <option value={true}>On</option>
    <option value={false}>Off</option>
  </select>
</label>
