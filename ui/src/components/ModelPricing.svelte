<script module lang="ts">
  export type Rates = {
    input?: number;
    output?: number;
    cacheRead?: number;
    cacheWrite?: number;
  };
  type Quote = { model: string; rates: Rates };
</script>

<script lang="ts">
  import { apiUrl } from "../lib/apiPath";
  import { Button } from "$lib/components/ui/button/index.js";

  let { value = $bindable(), defaults, disabled }: {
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
  let matches = $derived(quotes.filter(q => q.model.toLowerCase().includes(search.trim().toLowerCase())).slice(0, 40));

  async function loadPrices() {
    loading = true;
    error = "";
    try {
      const res = await fetch(apiUrl("/api/pricing/litellm"));
      if (!res.ok) throw new Error();
      quotes = await res.json();
      search = "";
    } catch {
      error = "Couldn’t load LiteLLM prices. Enter rates manually or try again.";
    } finally {
      loading = false;
    }
  }

  function apply(quote: Quote) {
    value = { ...quote.rates };
    imported = quote.model;
    quotes = [];
  }
</script>

<fieldset {disabled} class="min-w-0 space-y-3 rounded-lg border p-3 text-sm">
  <legend class="px-1 font-semibold">Token pricing</legend>
  <div class="flex flex-wrap items-center justify-between gap-2">
    <label class="flex items-center gap-2 font-medium">
      <input type="checkbox" checked={!!value} onchange={(e) => {
        value = e.currentTarget.checked ? { ...defaults } : undefined;
        imported = "";
      }} />
      Custom rates
    </label>
    <Button type="button" size="sm" variant="outline" disabled={loading}
      onclick={() => quotes.length ? quotes = [] : loadPrices()}>
      {loading ? "Loading…" : quotes.length ? "Close price list" : "Import from LiteLLM"}
    </Button>
  </div>
  {#if error}<p role="alert" class="text-destructive">{error}</p>{/if}
  {#if quotes.length}
    <label class="grid gap-1 text-xs font-medium">
      Search LiteLLM models
      <input type="search" bind:value={search} placeholder="Provider or model name"
        onkeydown={(e) => { if (e.key === "Enter") e.preventDefault(); }}
        class="min-w-0 rounded-md border border-input bg-background px-3 py-2 text-sm" />
    </label>
    <div class="max-h-40 overflow-y-auto rounded-md border">
      {#each matches as quote (quote.model)}
        <button type="button" onclick={() => apply(quote)}
          class="block w-full px-3 py-2 text-left text-xs wrap-anywhere hover:bg-muted focus:bg-muted">
          {quote.model}
        </button>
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
  {:else if defaults}
    <p class="text-xs leading-relaxed text-muted-foreground">
      Configured USD per million tokens · Input {defaults.input} · Output {defaults.output} ·
      Cache read {defaults.cacheRead ?? defaults.input} · Cache write {defaults.cacheWrite ?? defaults.input}
    </p>
  {:else}
    <p class="text-xs text-muted-foreground">No price configured. Enter rates or import a model’s base prices.</p>
  {/if}
</fieldset>
