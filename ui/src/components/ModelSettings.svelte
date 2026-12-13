<script lang="ts">
  import { apiUrl } from "../lib/apiPath";
  import type { ModelRuntime } from "../lib/placement";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as Dialog from "$lib/components/ui/dialog/index.js";
  import { formatUptime } from "../lib/format";
  import { Settings2 } from "@lucide/svelte";
  import ThinkingTagSelect, { type ThinkingTagSettings } from "./ThinkingTagSelect.svelte";

  let { id, runtime, onSaved }: { id: string; runtime: ModelRuntime; onSaved: () => void } = $props();
  let editing = $state(false);
  let engine = $state("");
  let originalEngine = $state("");
  let label = $state("");
  let seconds = $state<number | undefined>();
  let saving = $state(false);
  let error = $state("");
  let thinkingTags = $state<ThinkingTagSettings>();
  let suppressThinkingTags = $state<boolean | null>(null);
  let thinkingError = $state("");
  let settingsRequest: AbortController | undefined;
  const settingsURL = $derived(apiUrl("/api/models/settings/" + encodeURIComponent(id)));

  function edit() {
    engine = originalEngine = runtime.engineOverride ?? "";
    label = runtime.labelOverride ?? "";
    seconds = runtime.source === "override" ? runtime.seconds : undefined;
    error = "";
    thinkingError = "";
    thinkingTags = undefined;
    suppressThinkingTags = null;
    editing = true;
    settingsRequest?.abort();
    settingsRequest = new AbortController();
    void loadThinkingTags(settingsRequest.signal);
  }

  async function loadThinkingTags(signal: AbortSignal) {
    try {
      const res = await fetch(settingsURL, { signal });
      if (!res.ok) throw new Error("Unable to load thinking tag settings.");
      const settings: ThinkingTagSettings = await res.json();
      if (signal.aborted) return;
      thinkingTags = settings;
      suppressThinkingTags = settings.override;
    } catch {
      if (!signal.aborted) thinkingError = "Unable to load thinking tag settings.";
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
          engine: engine === originalEngine ? undefined : engine || null,
          seconds: seconds ?? null,
          suppressThinkingTags: thinkingTags?.available ? suppressThinkingTags : undefined,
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
      <Dialog.Title>Model settings</Dialog.Title>
      <Dialog.Description class="wrap-anywhere">{id}</Dialog.Description>
    </Dialog.Header>
    <form class="grid gap-4" onsubmit={(event) => { event.preventDefault(); void save(); }}>
      <label class="grid gap-1.5 font-medium">Model label
        <input bind:value={label} maxlength="200" placeholder={runtime.defaultLabel || id} class="min-w-0 rounded-md border border-input bg-background px-3 py-2 text-sm text-foreground" />
      </label>
      {#if runtime.engineOptions?.length}
        <label class="grid min-w-0 gap-1.5 font-medium">
          Inference engine
          <select bind:value={engine} disabled={saving} class="min-w-0 rounded-md border border-input bg-background px-3 py-2 text-sm text-foreground">
            <option value="">Use configured engine ({runtime.defaultEngine})</option>
            {#each runtime.engineOptions as name (name)}
              <option value={name}>{name}</option>
            {/each}
          </select>
          <span class="text-xs font-normal text-muted-foreground">
            Changes apply on the next load. Unload a running model to switch sooner.
          </span>
        </label>
      {/if}
      <label class="grid gap-1.5 font-medium">Idle timeout (seconds)
        <input type="number" bind:value={seconds} min="0" max="2147483647" step="1" placeholder={runtime.source === "override" ? "Configured timeout" : String(runtime.seconds)}
          class="min-w-0 rounded-md border border-input bg-background px-3 py-2 text-sm text-foreground" />
        <span class="text-xs font-normal text-muted-foreground">Current timeout: {runtime.seconds === 0 ? "Disabled" : formatUptime(runtime.seconds * 1000)} ({runtime.source}). Enter 0 to disable idle unloading.</span>
      </label>
      {#if thinkingTags?.available}
        <div class="grid gap-1.5">
          <ThinkingTagSelect bind:value={suppressThinkingTags} settings={thinkingTags} disabled={saving} />
          <p class="text-xs text-muted-foreground">Applies to requests that explicitly turn thinking off.</p>
        </div>
      {:else if thinkingTags}
        <p class="text-xs text-muted-foreground">Thinking tag suppression requires verified token IDs for this model in YAML.</p>
      {:else if thinkingError}
        <p role="status" class="text-xs text-muted-foreground">{thinkingError}</p>
      {/if}
      <div class="space-y-1 text-xs leading-relaxed text-muted-foreground">
        <p>Leave a field blank to use its configured value.</p>
        {#if runtime.path}<p class="wrap-anywhere">Server path: {runtime.path}</p>{/if}
      </div>
      {#if error}<p role="alert" class="text-destructive">{error}</p>{/if}
      <Dialog.Footer>
        <Button type="button" variant="outline" disabled={saving} onclick={close}>Cancel</Button>
        <Button type="submit" disabled={saving}>{saving ? "Saving…" : "Save settings"}</Button>
      </Dialog.Footer>
    </form>
  </Dialog.Content>
</Dialog.Root>
