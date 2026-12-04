<script lang="ts">
  import { apiUrl } from "../lib/apiPath";
  import type { ModelRuntime } from "../lib/placement";
  import { Button } from "$lib/components/ui/button/index.js";
  import { Settings2 } from "@lucide/svelte";

  let { id, runtime, onSaved }: { id: string; runtime: ModelRuntime; onSaved: () => void } = $props();
  let editing = $state(false);
  let label = $state("");
  let seconds = $state<number | undefined>();
  let saving = $state(false);
  let error = $state("");

  function edit() {
    label = runtime.labelOverride ?? "";
    seconds = runtime.source === "override" ? runtime.seconds : undefined;
    error = "";
    editing = true;
  }

  async function save() {
    if (saving) return;
    saving = true;
    error = "";
    try {
      const res = await fetch(apiUrl("/api/models/settings/" + encodeURIComponent(id)), {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ label, seconds: seconds ?? null }),
      });
      if (!res.ok) throw new Error((await res.text()).trim() || "Unable to save model settings");
      onSaved();
      editing = false;
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    } finally {
      saving = false;
    }
  }
</script>

{#if editing}
  <form aria-label={"Settings for " + id} class="bg-muted/30 grid w-full gap-3 rounded-md border p-3 sm:grid-cols-[minmax(0,2fr)_minmax(0,1fr)]" onsubmit={(event) => { event.preventDefault(); void save(); }}>
    <label class="grid gap-1.5 font-medium">Model label
      <input bind:value={label} maxlength="200" placeholder={runtime.defaultLabel || id} class="bg-background min-w-0 rounded border px-2.5 py-2 text-sm text-foreground" />
    </label>
    {#if runtime.seconds > 0}
      <label class="grid gap-1.5 font-medium">Idle timeout (seconds)
        <input type="number" bind:value={seconds} min="1" max="2147483647" step="1" placeholder={runtime.source === "override" ? "Configured timeout" : String(runtime.seconds)}
          class="bg-background min-w-0 rounded border px-2.5 py-2 text-sm text-foreground" />
      </label>
    {/if}
    <div class="text-muted-foreground space-y-1 sm:col-span-2">
      <p>Leave a field blank to use its configured value. Clients send the model ID <code class="break-all">{id}</code>.</p>
      {#if runtime.path}<p class="break-all">Server path · {runtime.path}</p>{/if}
    </div>
    <div class="flex gap-2 sm:col-span-2">
      <Button type="submit" size="sm" disabled={saving}>{saving ? "Saving…" : "Save settings"}</Button>
      <Button type="button" size="sm" variant="ghost" disabled={saving} onclick={() => editing = false}>Cancel</Button>
    </div>
    {#if error}<span role="alert" class="text-destructive sm:col-span-2">{error}</span>{/if}
  </form>
{:else}
  {#if runtime.seconds > 0}<span>Idle timeout {runtime.seconds}s · {runtime.source}</span>{/if}
  <button type="button" class="text-muted-foreground hover:text-foreground inline-flex items-center gap-1 underline underline-offset-4"
    aria-label={"Configure " + id} onclick={edit}><Settings2 class="size-3.5" />Configure</button>
{/if}
