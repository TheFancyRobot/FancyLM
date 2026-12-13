<script module lang="ts">
  export type Rates = {
    input?: number;
    output?: number;
    cacheRead?: number;
    cacheWrite?: number;
  };
  type Quote = { model: string; rates: Rates };
  export type PriceMatch = {
    source: string;
    model?: string;
    baseModel?: string;
    confidence?: string;
    rates?: Rates;
    syncedAt?: string;
    stale?: boolean;
    suggestions?: Quote[];
  };
  const sources: Record<string, string> = {
    disabled: "Automatic matching off", pending: "Waiting for LiteLLM sync",
    unpriced: "No reliable match", suggested: "Confirmation needed",
    manual: "Custom rates", configured: "Configured rates",
    mapped: "Following LiteLLM", missing: "Linked price unavailable",
    exact: "Exact LiteLLM match", normalized: "Normalized LiteLLM match",
    base: "Base model match",
  };
</script>

<script lang="ts">
  import { apiUrl } from "../lib/apiPath";
  import { Button } from "$lib/components/ui/button/index.js";

  let { id, value = $bindable(), mapping = $bindable(), defaults, defaultMapping, match, disabled }: {
    id: string;
    mapping: string;
    defaultMapping?: string;
    match?: PriceMatch;
    value: Rates | undefined;
    defaults?: Rates;
    disabled: boolean;
  } = $props();

  const fields = [
    ["input", "Input"], ["output", "Output"],
    ["cacheRead", "Cache read"], ["cacheWrite", "Cache write"],
  ] as const;
  let quotes = $state.raw<Quote[]>([]);
  let search = $state("");
  let loading = $state(false);
  let error = $state("");
  let imported = $state("");
  let preview = $state.raw<PriceMatch>();
  let selected = $state.raw<Quote>();
  let candidates = $derived(preview ?? match);
  let suggestions = $derived(candidates?.suggestions ??
    (preview?.model && preview.rates ? [{ model: preview.model, rates: preview.rates }] : []));
  let matches = $derived(quotes.filter(q => q.model.toLowerCase().includes(search.trim().toLowerCase())).slice(0, 40));

  async function loadPrices() {
    loading = true;
    error = "";
    try {
      const res = await fetch(apiUrl("/api/pricing/litellm?model=" + encodeURIComponent(id)));
      if (!res.ok) throw new Error();
      const data = await res.json();
      quotes = data.quotes;
      preview = data.match;
      search = "";
    } catch {
      error = "Couldn’t load LiteLLM prices. Enter rates manually or try again.";
    } finally {
      loading = false;
    }
  }

  function follow(quote: Quote) {
    selected = quote;
    mapping = quote.model;
    quotes = [];
    preview = undefined;
  }

  function apply(quote: Quote) {
    value = { ...quote.rates };
    imported = quote.model;
    preview = undefined;
    quotes = [];
  }
</script>

{#snippet choice(quote: Quote)}
  <div class="flex flex-wrap items-center gap-2 border-b px-2 py-2 text-xs last:border-0">
    <span class="min-w-32 flex-1 wrap-anywhere">
      {quote.model}
      <span class="block text-muted-foreground">Input ${quote.rates.input} · Output ${quote.rates.output}</span>
    </span>
    {#if !value && !defaults}
      <Button type="button" size="sm" variant="outline" onclick={() => follow(quote)}>Follow</Button>
    {/if}
    <Button type="button" size="sm" variant="outline" onclick={() => apply(quote)}>Copy rates</Button>
  </div>
{/snippet}

<fieldset {disabled} class="min-w-0 space-y-3 rounded-lg border p-3 text-sm">
  <legend class="px-1 font-semibold">Token pricing</legend>
  <p class="text-xs text-muted-foreground">
    USD per million tokens. LiteLLM estimates equivalent API spend and excludes local running costs.
  </p>
  {#if match}
    <div class="space-y-1 rounded-md bg-muted/50 p-2 text-xs wrap-anywhere">
      <p class="font-medium">Current · {sources[match.source] ?? match.source}
        {#if match.confidence && match.confidence !== "explicit"} · {match.confidence} confidence{/if}
      </p>
      {#if match.model}<p>{match.model}</p>{/if}
      {#if match.baseModel}<p>Declared base · {match.baseModel}</p>{/if}
      {#if match.rates}
        <p>Input ${match.rates.input} · Output ${match.rates.output} · Cache read ${match.rates.cacheRead ?? match.rates.input} · Cache write ${match.rates.cacheWrite ?? match.rates.input}</p>
      {/if}
      {#if match.syncedAt}
        <p>Last sync · {new Date(match.syncedAt).toLocaleString()}{match.stale ? " · Refresh overdue" : ""}</p>
      {/if}
    </div>
  {:else}
    <p class="text-xs text-muted-foreground">Automatic matching is off. Follow a price below or enable <code>priceSync.enabled</code> in YAML.</p>
  {/if}
  {#if mapping || defaultMapping}
    <div class="space-y-1 text-xs wrap-anywhere">
      <p>LiteLLM link · {mapping || defaultMapping}</p>
      {#if value || defaults}<p>Manual rates take priority over this link.</p>{/if}
      {#if selected && mapping === selected.model}
        <p>Save to follow price changes. Input ${selected.rates.input} · Output ${selected.rates.output} · Cache read ${selected.rates.cacheRead ?? selected.rates.input} · Cache write ${selected.rates.cacheWrite ?? selected.rates.input}</p>
      {/if}
      {#if mapping}
        <Button type="button" variant="outline" size="sm" onclick={() => { mapping = ""; selected = undefined; }}>Remove link</Button>
      {/if}
    </div>
  {/if}
  <div class="flex flex-wrap items-center justify-between gap-2">
    <label class="flex items-center gap-2 font-medium">
      <input type="checkbox" checked={!!value} onchange={(e) => {
        value = e.currentTarget.checked ? { ...(defaults ?? match?.rates) } : undefined;
        imported = "";
      }} />
      Custom rates
    </label>
    <Button type="button" size="sm" variant="outline" disabled={loading}
      onclick={() => {
        if (quotes.length) {
          quotes = [];
          preview = undefined;
        } else {
          void loadPrices();
        }
      }}>
      {loading ? "Loading…" : quotes.length ? "Close price list" : "Find LiteLLM prices"}
    </Button>
  </div>
  {#if error}<p role="alert" class="text-destructive">{error}</p>{/if}
  {#if preview?.syncedAt}
    <p class="text-xs text-muted-foreground">List from {new Date(preview.syncedAt).toLocaleString()}{preview.stale ? " · Refresh failed, showing saved prices" : ""}</p>
  {/if}
  {#if suggestions.length && !selected && !imported}
    <p class="text-xs">Suggested prices · {value || defaults ? "Copy to edit custom rates." : "Follow for automatic updates or copy a fixed rate."}</p>
    <div class="max-h-44 overflow-y-auto rounded-md border">
      {#each suggestions as quote (quote.model)}
        {@render choice(quote)}
      {/each}
    </div>
  {/if}
  {#if quotes.length}
    <label class="grid gap-1 text-xs font-medium">
      Search LiteLLM models
      <input type="search" bind:value={search} placeholder="Provider or model name"
        onkeydown={(e) => { if (e.key === "Enter") e.preventDefault(); }}
        class="min-w-0 rounded-md border border-input bg-background px-3 py-2 text-sm" />
    </label>
    <div class="max-h-40 overflow-y-auto rounded-md border">
      {#each matches as quote (quote.model)}
        {@render choice(quote)}
      {:else}
        <p class="p-3 text-xs">No matching prices. Try a shorter name.</p>
      {/each}
    </div>
  {/if}
  {#if imported}
    <p class="text-xs wrap-anywhere text-muted-foreground">Copied base rates for {imported}. Review before saving. Prices won’t update automatically.</p>
  {/if}
  {#if value}
    <p class="text-xs text-muted-foreground">USD per million tokens. Blank cache rates use the input rate.</p>
    <div class="grid grid-cols-2 gap-3">
      {#each fields as [key, label] (key)}
        {@const required = key === "input" || key === "output"}
        <label class="grid min-w-0 gap-1 text-xs font-medium">
          {label}
          <input type="number" min="0" max="1000000" step="0.000001" {required}
            placeholder={required ? "Required" : String(value.input ?? "Input rate")}
            bind:value={value[key]} class="min-w-0 rounded-md border border-input bg-background px-3 py-2 text-sm tabular-nums" />
        </label>
      {/each}
    </div>
  {:else if !match?.rates && !mapping && !defaults}
    <p class="text-xs text-muted-foreground">Unpriced requests have no cost estimate.</p>
  {/if}
</fieldset>
