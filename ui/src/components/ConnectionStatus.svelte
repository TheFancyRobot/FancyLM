<script lang="ts">
  import { connectionState } from "../stores/theme";

  const states = {
    connected: { color: "bg-success", label: "Connected" },
    connecting: { color: "bg-warning", label: "Connecting" },
    disconnected: { color: "bg-destructive", label: "Disconnected" },
  };
  let status = $derived(states[$connectionState]);
</script>

<div
  role="status"
  class="flex min-h-8 items-center gap-2 rounded-md bg-sidebar-accent/60 px-2.5 text-xs font-medium text-sidebar-foreground group-data-[collapsible=icon]:justify-center group-data-[collapsible=icon]:px-0"
  title="Event stream: {status.label}"
>
  <span class="size-2 shrink-0 rounded-full {status.color}" aria-hidden="true"></span>
  <span class="truncate group-data-[collapsible=icon]:sr-only">{status.label}</span>
</div>
