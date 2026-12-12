<script lang="ts">
  import type { HistogramData } from "../lib/types";

  let { data, label, colorClass }: { data: HistogramData; label: string; colorClass: string } = $props();

  const format = new Intl.NumberFormat(undefined, { maximumFractionDigits: 1 });
  const plot = { x: 38, y: 12, width: 420, height: 82 };
  const baseline = plot.y + plot.height;

  let total = $derived(data.bins.reduce((sum, count) => sum + count, 0));
  let maxCount = $derived(data.bins.reduce((max, count) => Math.max(max, count), 0));
  let barWidth = $derived(plot.width / Math.max(data.bins.length, 1));
  let ticks = $derived(maxCount > 1 ? [0, Math.floor(maxCount / 2), maxCount] : [0, maxCount]);
</script>

{#if total > 0}
  {#if data.max > data.min}
    <svg viewBox="0 0 474 119" class="mt-1 block w-full text-muted-foreground" role="img" aria-label={`${label}. ${total} measured requests from ${format.format(data.min)} to ${format.format(data.max)} tokens per second.`}>
      {#each ticks as count (count)}
        {@const y = baseline - (count / maxCount) * plot.height}
        <line x1={plot.x} x2={plot.x + plot.width} y1={y} y2={y} stroke="var(--border)" />
        <text x={plot.x - 7} y={y + 4} font-size="12" fill="currentColor" text-anchor="end">{count}</text>
      {/each}
      {#each data.bins as count, index (index)}
        {#if count > 0}
          {@const barHeight = (count / maxCount) * plot.height}
          {@const start = data.min + index * data.binSize}
          <rect
            x={plot.x + index * barWidth + 1}
            y={baseline - barHeight}
            width={Math.max(barWidth - 2, 1)}
            height={barHeight}
            rx="2"
            fill="currentColor"
            class={colorClass}
          >
            <title>{format.format(start)}–{format.format(start + data.binSize)} tokens/s · {count} requests</title>
          </rect>
        {/if}
      {/each}
      <text x={plot.x} y="112" font-size="12" fill="currentColor">{format.format(data.min)}</text>
      <text x={plot.x + plot.width} y="112" font-size="12" fill="currentColor" text-anchor="end">{format.format(data.max)} tokens/s</text>
    </svg>
  {:else}
    <p class="mt-2 text-xl font-semibold tracking-tight tabular-nums {colorClass}">
      {format.format(data.p50)} <span class="text-xs font-medium text-muted-foreground">tokens/s</span>
    </p>
  {/if}
  <div class="mt-1 flex flex-wrap items-baseline gap-x-4 gap-y-0.5 text-xs text-muted-foreground">
    <span>{total === 1 ? "1 measured request" : `${total.toLocaleString()} measured requests`}</span>
    {#if data.max > data.min}
      <span>Median <strong class="font-medium text-foreground">{format.format(data.p50)}</strong> tokens/s</span>
      <span>P95 <strong class="font-medium text-foreground">{format.format(data.p95)}</strong> tokens/s</span>
      <span>P99 <strong class="font-medium text-foreground">{format.format(data.p99)}</strong> tokens/s</span>
    {/if}
  </div>
{:else}
  <p class="py-6 text-sm text-muted-foreground">No measured requests to chart yet.</p>
{/if}
