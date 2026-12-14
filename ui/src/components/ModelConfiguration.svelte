<script lang="ts">
  import { onMount } from "svelte";
  import { apiUrl } from "../lib/apiPath";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as Dialog from "$lib/components/ui/dialog/index.js";

  let { id, saving = $bindable(), onSaved, onBack }: {
    id: string;
    saving: boolean;
    onSaved: () => void;
    onBack: () => void;
  } = $props();

  const fields = [
    ["context", "Context window (tokens)", 1, 67108864],
    ["parallel", "Parallel sequences", 1, 1024],
    ["concurrencyLimit", "Concurrent requests", 0],
    ["unloadTimeout", "Unload timeout (s)", 0],
    ["connect", "Connect timeout (s)", 0],
    ["responseHeader", "Response header timeout (s)", 0],
    ["idleConn", "Idle connection timeout (s)", 0],
    ["keepalive", "TCP keepalive (s)", 0],
    ["tlsHandshake", "TLS handshake timeout (s)", 0],
    ["expectContinue", "Expect continue timeout (s)", 0],
  ] as const;
  const drafting = [["polystrataMtp", "PolyStrata"], ["mtp", "llama.cpp"], ["ikMtp", "ik_llama.cpp"]] as const;
  type Values = Partial<Record<(typeof drafting)[number][0], string>> & Partial<Record<(typeof fields)[number][0], number>> & {hybrid?: string; ramMiB?: number; expertCacheMiB?: number};
  type Configuration = {
    current: Values;
    overrides: Values & { advanced?: string };
    advancedEnabled: boolean;
    hasAdvanced: boolean;
  };
  const url = $derived(apiUrl("/api/models/configuration/" + encodeURIComponent(id)));
  const control = "min-w-0 w-full rounded-md border border-input bg-background px-3 py-2 text-sm font-normal text-foreground";
  let data = $state<Configuration>();
  let values = $state<Values>({});
  let key = $state("");
  let advanced = $state("");
  let unlocked = $state(false);
  let error = $state("");
  let loading = $state(false);
  const controller = new AbortController();

  onMount(() => {
    void load(false);
    return () => controller.abort();
  });

  async function load(unlock: boolean) {
    error = "";
    loading = true;
    try {
      const res = await fetch(url, {
        signal: controller.signal,
        headers: unlock ? { "X-FancyLM-Model-Editor-Key": key } : {},
      });
      if (!res.ok) throw new Error((await res.text()).trim() || "Unable to load configuration");
      const next: Configuration = await res.json();
      if (!unlock) values = { ...next.overrides };
      data = next;
      unlocked = unlock;
      advanced = next.overrides.advanced ?? "";
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    } finally {
      loading = false;
    }
  }

  async function save() {
    if (saving || loading || !data) return;
    saving = true;
    error = "";
    try {
      const headers = new Headers({ "Content-Type": "application/json" });
      if (unlocked) headers.set("X-FancyLM-Model-Editor-Key", key);
      const res = await fetch(url, {
        method: "PUT",
        headers,
        body: JSON.stringify({
          overrides: { ...values, advanced: unlocked ? advanced : undefined },
          updateAdvanced: unlocked,
        }),
      });
      if (!res.ok) throw new Error((await res.text()).trim() || "Unable to save configuration");
      onSaved();
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    } finally {
      saving = false;
    }
  }
</script>

<form class="grid min-w-0 gap-4" onsubmit={(event) => { event.preventDefault(); void save(); }}>
  {#if data}
    <fieldset disabled={saving || loading} class="grid min-w-0 gap-3">
      <p class="text-xs text-muted-foreground">Current values appear below each field. Leave a field blank to inherit its configured value.</p>
      <div class="grid min-w-0 gap-3 sm:grid-cols-2">
        {#each fields as field (field[0])}
          {@const name = field[0]}
          {#if data.current[name] !== undefined}
            <div class={["grid min-w-0 content-start gap-1 text-sm font-medium", name === "context" && "sm:col-span-2"]}>
              <label for={"model-config-" + name}>{field[1]}</label>
              <input id={"model-config-" + name} class={control} type="number" min={field[2]} max={field[3] ?? 2147483647} step="1"
                placeholder="Use configured value" bind:value={values[name]} aria-label={field[1]} />
              <span class="text-xs font-normal text-muted-foreground">Current {data.current[name]?.toLocaleString()}</span>
              {#if name === "context"}
                <span class="flex flex-wrap gap-1.5 pt-1">
                  {#each [16, 32, 64, 128, 256] as size}
                    <button type="button" class="rounded-md border px-2 py-1 text-xs hover:bg-accent aria-pressed:bg-primary aria-pressed:text-primary-foreground"
                      aria-pressed={values.context === size * 1024} onclick={() => values.context = size * 1024}>{size}K</button>
                  {/each}
                </span>
              {/if}
            </div>
          {/if}
        {/each}
      </div>
      {#if drafting.some(([name]) => data?.current[name])}
        <fieldset class="grid gap-3 rounded-md border p-3 text-sm">
          <legend class="px-1 font-medium">Multi-token prediction (MTP)</legend>
          {#each drafting as [name, title]}
            {#if data.current[name]}
              <label class="grid items-center gap-2 sm:grid-cols-[7rem_1fr]">{title}
                <select class={control} aria-label={title + " MTP"} value={values[name] ?? ""} onchange={(event) => values[name] = event.currentTarget.value || undefined}>
                  <option value="">Use configured mode ({data.current[name]})</option>
                  <option value="auto">Automatic</option>
                  <option value="on">On</option>
                  <option value="off">Off</option>
                </select>
              </label>
            {/if}
          {/each}
          <p class="text-muted-foreground text-xs">Automatic follows the PolyStrata profile and preserves explicit llama.cpp settings. Otherwise drafting stays off. Turning it on requires a compatible head or a configured draft file.</p>
        </fieldset>
      {/if}
      {#if data.current.hybrid}
        <fieldset class="grid gap-3 rounded-md border p-3 text-sm">
          <legend class="px-1 font-medium">llama.cpp memory placement</legend>
          <label class="grid gap-1 font-medium">Execution mode
            <select class={control} value={values.hybrid ?? ""} onchange={(event) => values.hybrid = event.currentTarget.value || undefined}>
              <option value="">Use configured mode ({data.current.hybrid})</option>
              <option value="auto">Automatic · GPU first, then hybrid</option>
              <option value="gpu">GPU only</option>
              <option value="hybrid">Require CPU offload</option>
            </select>
          </label>
          <div class="grid gap-3 sm:grid-cols-2">
            <label class="grid gap-1">Host RAM limit (MiB)
              <input class={control} type="number" min="0" max="2147483647" step="1" bind:value={values.ramMiB} placeholder={String(data.current.ramMiB || "Automatic")} />
            </label>
            <label class="grid gap-1">Expert cache limit (MiB)
              <input class={control} type="number" min="0" max="2147483647" step="1" bind:value={values.expertCacheMiB} placeholder={String(data.current.expertCacheMiB ?? "Automatic")} />
            </label>
          </div>
          <p class="text-muted-foreground text-xs">Zero RAM uses available memory with headroom. Zero cache keeps offloaded experts on the CPU. Dense models offload feed-forward layers. Explicit llama.cpp placement flags take priority.</p>
        </fieldset>
      {/if}
      <details class="min-w-0 rounded-md border p-3 text-sm">
        <summary class="cursor-pointer font-medium">Advanced model YAML{data.hasAdvanced ? " · Overrides saved" : ""}</summary>
        <div class="mt-3 grid min-w-0 gap-2">
          {#if !data.advancedEnabled}
            <p class="text-xs text-muted-foreground">Set FANCYLM_MODEL_EDITOR_KEY on the server to enable advanced editing. This grants access to worker commands and environment variables.</p>
          {:else if !unlocked}
            <label class="grid gap-1">Model editor key
              <input class={control} type="password" autocomplete="off" bind:value={key}
                onkeydown={(event) => { if (event.key === "Enter") { event.preventDefault(); if (key) void load(true); } }} />
            </label>
            <Button type="button" variant="outline" disabled={!key} onclick={() => load(true)}>Unlock editor</Button>
          {:else}
            <label class="grid min-w-0 gap-1">Model overrides
              <textarea class={control + " font-mono"} rows="9" spellcheck="false" bind:value={advanced}
                placeholder={"description: Local chat model\ntimeouts:\n  keepalive: 60"}></textarea>
            </label>
            <p class="text-xs text-muted-foreground">Enter fields from one model entry. Lists replace configured lists. Blank YAML removes saved YAML overrides. Individual dashboard controls take precedence.</p>
          {/if}
        </div>
      </details>
    </fieldset>
    <p class="text-xs text-muted-foreground">Save when all local workers are unloaded. Saving refreshes the catalog. Larger contexts can require more memory.</p>
  {:else if loading}
    <p role="status">Loading configuration…</p>
  {/if}
  {#if error}<p role="alert" class="wrap-anywhere text-sm text-destructive">{error}</p>{/if}
  <Dialog.Footer>
    <Button type="button" variant="outline" disabled={saving} onclick={onBack}>Back</Button>
    <Button type="submit" disabled={!data || saving || loading}>{saving ? "Saving…" : "Save configuration"}</Button>
  </Dialog.Footer>
</form>
