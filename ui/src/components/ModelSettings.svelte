<script lang="ts">
  import { apiUrl } from "../lib/apiPath";
  import ModelConfiguration from "./ModelConfiguration.svelte";
  import PolyStrataSettings from "./PolyStrataSettings.svelte";
  import type { ModelRuntime, PolyStrataSplit } from "../lib/placement";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as Dialog from "$lib/components/ui/dialog/index.js";
  import { formatUptime } from "../lib/format";
  import { Settings2 } from "@lucide/svelte";
  import ModelPricing, { type Rates, type PriceMatch } from "./ModelPricing.svelte";
  import ThinkingTagSelect, { type ThinkingTagSettings } from "./ThinkingTagSelect.svelte";

  let { id, runtime, onSaved }: { id: string; runtime: ModelRuntime; onSaved: () => void } = $props();
  let configuring = $state(false);
  let editing = $state(false);
  let engine = $state("");
  let originalEngine = $state("");
  const strataName = $derived(runtime.splitEngine === "xolotl" ? "Xolotl" : "PolyStrata");
  let split = $state<PolyStrataSplit>();
  let originalSplit: PolyStrataSplit | undefined;
  let label = $state("");
  let seconds = $state<number | undefined>();
  let saving = $state(false);
  let error = $state("");
  type Settings = ThinkingTagSettings & { pricing?: Rates; defaultPricing?: Rates; priceMapping?: string; defaultMapping?: string; priceMatch?: PriceMatch };
  let settingsData = $state<Settings>();
  let pricing = $state<Rates>();
  let priceMapping = $state("");
  let suppressThinkingTags = $state<boolean | null>(null);
  let loadError = $state("");
  let settingsRequest: AbortController | undefined;
  const settingsURL = $derived(apiUrl("/api/models/settings/" + encodeURIComponent(id)));

  function edit() {
    configuring = false;
    engine = originalEngine = runtime.engineOverride ?? "";
    originalSplit = runtime.polystrataOverride;
    split = originalSplit ? { ...originalSplit } : undefined;
    label = runtime.labelOverride ?? "";
    seconds = runtime.source === "override" ? runtime.seconds : undefined;
    error = "";
    loadError = "";
    settingsData = undefined;
    pricing = undefined;
    priceMapping = "";
    suppressThinkingTags = null;
    editing = true;
    settingsRequest?.abort();
    settingsRequest = new AbortController();
    void loadSettings(settingsRequest.signal);
  }

  async function loadSettings(signal: AbortSignal) {
    try {
      const res = await fetch(settingsURL, { signal });
      if (!res.ok) throw new Error("Unable to load pricing and thinking tag settings.");
      const settings: Settings = await res.json();
      if (signal.aborted) return;
      settingsData = settings;
      priceMapping = settings.priceMapping ?? "";
      pricing = settings.pricing ? { ...settings.pricing } : undefined;
      suppressThinkingTags = settings.override;
    } catch {
      if (!signal.aborted) loadError = "Unable to load pricing and thinking tag settings.";
    }
  }

  function close() {
    settingsRequest?.abort();
    editing = false;
  }

  function preventDismissWhileSaving(event: Event) {
    if (saving) event.preventDefault();
  }

  async function save() {
    if (saving) return;
    saving = true;
    error = "";
    try {
      const res = await fetch(settingsURL, {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          label,
          polystrata: JSON.stringify(split) === JSON.stringify(originalSplit) ? undefined : split ?? null,
          priceMapping: settingsData && priceMapping !== (settingsData.priceMapping ?? "") ? priceMapping : undefined,
          pricing: settingsData && JSON.stringify(pricing) !== JSON.stringify(settingsData.pricing) ? pricing ?? null : undefined,
          engine: engine === originalEngine ? undefined : engine || null,
          seconds: seconds ?? null,
          suppressThinkingTags: settingsData?.available ? suppressThinkingTags : undefined,
        }),
      });
      if (!res.ok) throw new Error((await res.text()).trim() || "Unable to save model settings");
      onSaved();
      close();
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    } finally {
      saving = false;
    }
  }
</script>

<Dialog.Root open={editing} onOpenChange={(open) => {
  if (open) edit();
  else if (!saving) close();
}}>
  <Dialog.Trigger aria-label={"Configure " + id} title="Configure model">
    {#snippet child({ props })}
      <Button {...props} variant="ghost" size="icon" class="size-9 text-muted-foreground">
        <Settings2 class="size-4" />
      </Button>
    {/snippet}
  </Dialog.Trigger>
  <Dialog.Content
    class="max-h-[calc(100dvh-2rem)] overflow-y-auto p-5 sm:max-w-lg sm:p-6"
    showCloseButton={!saving}
    onEscapeKeydown={preventDismissWhileSaving}
    onInteractOutside={preventDismissWhileSaving}
  >
    <Dialog.Header class="min-w-0 pr-7">
      <Dialog.Title>{configuring ? "Model configuration" : "Model settings"}</Dialog.Title>
      <Dialog.Description class="wrap-anywhere">{id}</Dialog.Description>
    </Dialog.Header>
    {#if configuring}
      <ModelConfiguration {id} bind:saving onBack={() => configuring = false} onSaved={() => { onSaved(); close(); }} />
    {:else}
    <form class="grid gap-4" onsubmit={(event) => { event.preventDefault(); void save(); }}>
      <Button type="button" variant="outline" disabled={saving} onclick={() => configuring = true}>
        {runtime.engine ? "Context and model configuration" : "Model configuration"}
      </Button>
      <label class="grid gap-1.5 font-medium">Model label
        <input bind:value={label} maxlength="200" placeholder={runtime.defaultLabel || id} class="min-w-0 rounded-md border border-input bg-background px-3 py-2 text-sm text-foreground" />
      </label>
      {#if runtime.engineOptions?.length}
        <label class="grid min-w-0 gap-1.5 font-medium">
          Inference engine
          <select bind:value={engine} disabled={saving} class="min-w-0 rounded-md border border-input bg-background px-3 py-2 text-sm text-foreground">
            <option value="">{runtime.automatic ? "Automatic" : "Use configured engine (" + runtime.defaultEngine + ")"}</option>
            {#each runtime.engineOptions as name (name)}
              <option value={name}>{name === "auto" ? "Automatic" : name}</option>
            {/each}
          </select>
          <span class="text-xs font-normal text-muted-foreground">
            {#if (!engine && runtime.automatic) || engine === "auto"}
              {runtime.splitEngine && runtime.defaultEngine === runtime.splitEngine ? `Prefers ${strataName} on ROCm and llama.cpp on CUDA. Checks memory before unloading an idle model.` : "Checks compatible engines against the configured model, available hardware and memory."}
            {:else if engine}
              Only {engine} will be used on the next load.
              {#if engine === "xolotl" && runtime.defaultEngine !== "xolotl"}FancyLM prepares a temporary DeepSeek pack from the mounted GGUF shards.{/if}
            {/if}
            Running requests keep their current engine.
          </span>
        </label>
      {/if}
      {#if runtime.polystrataDefault && (!runtime.engineOptions || runtime.defaultEngine === runtime.splitEngine || engine === runtime.splitEngine)}
        <PolyStrataSettings engine={strataName} defaults={runtime.polystrataDefault} bind:value={split} disabled={saving} />
      {/if}
      <label class="grid gap-1.5 font-medium">Idle timeout (seconds)
        <input type="number" bind:value={seconds} min="0" max="2147483647" step="1" placeholder={runtime.source === "override" ? "Configured timeout" : String(runtime.seconds)}
          class="min-w-0 rounded-md border border-input bg-background px-3 py-2 text-sm text-foreground" />
        <span class="text-xs font-normal text-muted-foreground">Current timeout: {runtime.seconds === 0 ? "Disabled" : formatUptime(runtime.seconds * 1000)} ({runtime.source}). Enter 0 to disable idle unloading.</span>
      </label>
      {#if settingsData}
        <ModelPricing
          {id} bind:value={pricing} bind:mapping={priceMapping}
          match={settingsData.priceMatch} defaults={settingsData.defaultPricing}
          defaultMapping={settingsData.defaultMapping} disabled={saving}
        />
      {/if}
      {#if settingsData?.available}
        <div class="grid gap-1.5">
          <ThinkingTagSelect bind:value={suppressThinkingTags} settings={settingsData} disabled={saving} />
          <p class="text-xs text-muted-foreground">Applies to requests that explicitly turn thinking off.</p>
        </div>
      {:else if settingsData}
        <p class="text-xs text-muted-foreground">Thinking tag suppression requires verified token IDs for this model in YAML.</p>
      {:else if loadError}
        <p role="status" class="text-xs text-muted-foreground">{loadError}</p>
      {/if}
      <div class="space-y-1 text-xs leading-relaxed text-muted-foreground">
        <p>Blank labels and idle timeouts use their configured values.</p>
        {#if runtime.path}<p class="wrap-anywhere">Server path: {runtime.path}</p>{/if}
      </div>
      {#if error}<p role="alert" class="text-destructive">{error}</p>{/if}
      <Dialog.Footer>
        <Button type="button" variant="outline" disabled={saving} onclick={close}>Cancel</Button>
        <Button type="submit" disabled={saving}>{saving ? "Saving…" : "Save settings"}</Button>
      </Dialog.Footer>
    </form>
    {/if}
  </Dialog.Content>
</Dialog.Root>
