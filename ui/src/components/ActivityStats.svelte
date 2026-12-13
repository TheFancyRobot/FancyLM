<script lang="ts">
  import { Activity, ChevronDown, Database, ListChecks, Sparkles } from "@lucide/svelte";
  import type { ActivityStatsData } from "../lib/types";
  import { persistentStore } from "../stores/persistent";
  import { formatCost } from "../lib/format";
  import TokenHistogram from "./TokenHistogram.svelte";

  let { stats }: { stats: ActivityStatsData | null } = $props();

  const number = new Intl.NumberFormat();
  const compact = new Intl.NumberFormat(undefined, { notation: "compact", maximumFractionDigits: 1 });
  const histogramCollapsed = persistentStore<boolean>("activity-histogram-collapsed", false);

  let metrics = $derived([
    { label: "Completed requests", value: stats?.total_requests, icon: ListChecks },
    { label: "Input tokens", value: stats?.total_input_tokens, icon: Activity },
    { label: "Generated tokens", value: stats?.total_output_tokens, icon: Sparkles },
    { label: "Cached tokens", value: stats?.total_cache_tokens, icon: Database },
  ]);
  let histograms = $derived([
    { title: "Prompt processing", label: "Prompt processing speed", color: "text-chart-2", data: stats?.prompt_histogram },
    { title: "Token generation", label: "Token generation speed", color: "text-chart-3", data: stats?.gen_histogram },
  ]);
</script>

<section aria-labelledby="request-overview" class="space-y-3">
  <div class="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
    <h2 id="request-overview" class="pb-0 text-base font-semibold sm:text-lg">Request overview</h2>
    <span class="text-xs text-muted-foreground">All recorded activity</span>
  </div>

  <dl class="workspace-panel grid grid-cols-2 overflow-hidden sm:grid-cols-4">
    {#each metrics as metric, index (metric.label)}
      <div class={[
        "relative flex min-w-0 flex-col gap-2 border-border p-3 sm:p-4 xl:px-5 xl:py-4",
        index === 0 && "bg-[var(--brand-indigo)] text-white",
        index === 1 && "sm:border-r",
        index === 2 && "border-t border-r sm:border-t-0",
        index === 3 && "border-t sm:border-t-0",
      ]}>
        <dt class={[
          "flex items-center gap-2 text-xs font-medium sm:text-sm",
          index === 0 ? "text-white/90" : "text-muted-foreground",
        ]}>
          <metric.icon class={["size-4 shrink-0", index === 0 ? "text-[var(--brand-lime)]" : "text-chart-2"]} aria-hidden="true" />
          {metric.label}
        </dt>
        <dd class="text-2xl leading-none font-semibold tracking-tight tabular-nums sm:text-3xl">
          {#if metric.value !== undefined}
            <span class="xl:hidden" aria-label={number.format(metric.value)} title={number.format(metric.value)}>
              {compact.format(metric.value)}
            </span>
            <span class="hidden xl:inline">{number.format(metric.value)}</span>
          {:else}
            <span aria-label="Unavailable">—</span>
          {/if}
        </dd>
      </div>
    {/each}
  </dl>
  {#if stats?.model_costs?.length}
    <details class="workspace-panel group">
      <summary class="flex cursor-pointer list-none flex-wrap items-center gap-2 px-4 py-3 text-sm sm:px-5">
        <span class="font-semibold">Estimated cost by model</span>
        <span class="text-xs text-muted-foreground">{number.format(stats.priced_requests ?? 0)} priced requests</span>
        <span class="ml-auto font-semibold tabular-nums">{formatCost(stats.total_cost)}</span>
        <ChevronDown class="size-4 group-open:rotate-180" aria-hidden="true" />
      </summary>
      <p class="px-4 pb-3 text-xs text-muted-foreground sm:px-5">
        Token estimates use rates at request time. LiteLLM prices estimate equivalent API spend and exclude local hardware and electricity.
      </p>
      <table class="w-full border-t text-sm tabular-nums">
        <thead class="text-xs text-muted-foreground">
          <tr>
            <th class="px-4 py-2 text-left sm:px-5">Model</th>
            <th class="px-2 py-2 text-right">Requests</th>
            <th class="px-4 py-2 text-right sm:px-5">Cost (USD)</th>
          </tr>
        </thead>
        <tbody>
          {#each stats.model_costs as item (item.model)}
            <tr class="border-t">
              <td class="px-4 py-2 wrap-anywhere sm:px-5">{item.model}</td>
              <td class="px-2 py-2 text-right">{number.format(item.requests)}</td>
              <td class="px-4 py-2 text-right sm:px-5">{formatCost(item.cost)}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </details>
  {/if}
</section>

<section class="workspace-panel overflow-hidden" aria-labelledby="throughput-heading">
  <h2 id="throughput-heading" class="p-0">
    <button
      type="button"
      class="flex min-h-11 w-full items-center justify-between gap-3 px-4 py-2 text-left text-sm font-semibold hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset sm:px-5"
      aria-expanded={!$histogramCollapsed}
      aria-controls="throughput-distributions"
      onclick={() => ($histogramCollapsed = !$histogramCollapsed)}
    >
      Throughput distributions
      <ChevronDown class={["size-4 shrink-0 text-muted-foreground transition-transform motion-reduce:transition-none", !$histogramCollapsed && "rotate-180"]} aria-hidden="true" />
    </button>
  </h2>
  <div
    id="throughput-distributions"
    class="grid divide-y border-t sm:grid-cols-2 sm:divide-x sm:divide-y-0"
    class:hidden={$histogramCollapsed}
  >
    {#each histograms as histogram (histogram.title)}
      <div class="min-w-0 px-4 py-3 sm:px-5">
        <h3 class="pb-0 text-sm font-medium">{histogram.title}</h3>
        {#if histogram.data}
          <TokenHistogram data={histogram.data} label={histogram.label} colorClass={histogram.color} />
        {:else}
          <p class="py-6 text-sm text-muted-foreground">No measured requests to chart yet.</p>
        {/if}
      </div>
    {/each}
  </div>
</section>
