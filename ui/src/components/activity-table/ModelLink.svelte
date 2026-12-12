<script lang="ts">
  import { link } from "svelte-spa-router";
  import MiddleEllipsis from "./MiddleEllipsis.svelte";

  interface Props {
    model: string;
  }

  let { model }: Props = $props();

  let href = $derived(`/models/${encodeURIComponent(model)}`);
</script>

{#if model}
  <a href={href} use:link class="inline-block max-w-[41vw] align-middle font-medium text-primary hover:underline md:max-w-96" aria-label={model}>
    <MiddleEllipsis value={model} tailLength={12} />
  </a>
{:else}
  <span class="text-muted-foreground">-</span>
{/if}
