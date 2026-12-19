<script lang="ts">
  import { tick } from "svelte";
  import { ArrowRight, Copy, Pencil, Plus, RotateCcw, Search, Trash2 } from "@lucide/svelte";
  import { Button } from "$lib/components/ui/button/index.js";
  import * as Card from "$lib/components/ui/card/index.js";
  import { Input } from "$lib/components/ui/input/index.js";
  import { copyText } from "$lib/clipboard";
  import { activeProfile, profiles } from "../stores/api";
  import { aliasCatalog, aliasLoadError, editAlias, loadAliases, type Alias } from "../stores/aliases";
  import ModelSelector from "./playground/ModelSelector.svelte";

  let query = $state("");
  let mode = $state<"create" | "edit" | "delete" | null>(null);
  let original = $state<Alias>();
  let name = $state("");
  let target = $state("");
  let busy = $state(false);
  let error = $state("");
  let status = $state("");
  let nameInput = $state<HTMLInputElement | null>(null);

  const aliases = $derived(new Map(Object.entries($aliasCatalog?.aliases ?? {})));
  const defaults = $derived(new Map(Object.entries($aliasCatalog?.defaults ?? {})));
  const removed = $derived([...defaults].filter(([id]) => !aliases.has(id)));
  const choices = $derived($aliasCatalog?.targets ?? []);
  const targets = $derived(new Map(choices.map((option) => [option.value, option])));
  const pins = $derived($profiles.find((p) => p.id === $activeProfile)?.pins ?? {});
  const visible = $derived([...aliases].filter(([id, model]) =>
    id === original?.name || [id, model, targets.get(model)?.name].some((text) =>
      text?.toLowerCase().includes(query.trim().toLowerCase()))
  ).sort(([a], [b]) => a.localeCompare(b, undefined, { numeric: true })));
  const stale = $derived(original && aliases.get(original.name) !== original.target);
  const duplicate = $derived(name.trim() !== original?.name && aliases.has(name.trim()));
  const unchanged = $derived(name.trim() === original?.name && target === original?.target);

  async function begin(action: typeof mode, alias?: Alias) {
    mode = action;
    original = alias;
    name = alias?.name ?? "";
    target = alias?.target ?? "";
    error = status = "";
    await tick();
    nameInput?.focus();
  }

  async function save(before?: Alias, after?: Alias) {
    busy = true;
    error = status = "";
    try {
      await editAlias(before, after);
      mode = null;
      original = undefined;
      query = "";
      status = after ? `Saved ${after.name} → ${after.target}.` : `Deleted ${before?.name}.`;
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    } finally {
      busy = false;
    }
  }

  async function copy(id: string) {
    status = await copyText(id) ? `Copied ${id}.` : "Unable to copy. Select the alias and copy it manually.";
  }
</script>

{#snippet editor()}
  <form class="grid gap-3 bg-muted/35 p-4 sm:p-5" onsubmit={(e) => {
    e.preventDefault();
    if (!busy && name.trim() && target && !duplicate && !unchanged) void save(original, { name: name.trim(), target });
  }}>
    <div class="grid min-w-0 gap-3 md:grid-cols-[minmax(0,2fr)_auto_minmax(0,3fr)] md:items-end">
      <label class="grid min-w-0 gap-1.5 font-medium">
        Alias
        <Input bind:ref={nameInput} bind:value={name} required disabled={busy} autocomplete="off" spellcheck={false}
          class="bg-background font-mono" placeholder="fancylm:text:large" aria-invalid={duplicate} />
      </label>
      <ArrowRight class="mb-2 hidden size-4 text-muted-foreground md:block" />
      <div class="grid min-w-0 gap-1.5">
        <span class="font-medium">Target model</span>
        {#if choices.length}
          <ModelSelector bind:value={target} {choices} label="Target model" disabled={busy} placeholder="Search models and selectors" />
        {:else}
          <p class="text-muted-foreground">Add a model or connect a peer first.</p>
        {/if}
      </div>
    </div>
    {#if duplicate}
      <p class="text-destructive" role="alert">This alias already exists. Edit its target or choose a different name.</p>
    {:else if original && name.trim() !== original.name}
      <p class="text-[var(--warning-text)]">Renaming removes the old ID. Update clients that still use it.</p>
    {/if}
    {#if Object.hasOwn(pins, name.trim())}
      <p class="text-[var(--warning-text)]">The active profile “{$activeProfile}” overrides this name.</p>
    {/if}
    {#if original && defaults.has(original.name) && original.target !== defaults.get(original.name)}
      <button type="button" class="flex w-fit items-center gap-2 text-primary hover:underline" disabled={busy}
        onclick={() => { name = original!.name; target = defaults.get(name)!; }}>
        <RotateCcw class="size-3.5" /> Use YAML target {defaults.get(original.name)}
      </button>
    {/if}
    {#if error}<p role="alert" class="text-destructive wrap-anywhere">{error}</p>{/if}
    <div class="flex justify-end gap-2">
      <Button variant="outline" disabled={busy} onclick={() => begin(null)}>Cancel</Button>
      <Button type="submit" disabled={busy || !name.trim() || !target || duplicate || unchanged}>
        {busy ? "Saving…" : original ? "Save changes" : "Create alias"}
      </Button>
    </div>
  </form>
{/snippet}

<Card.Root class="gap-0 py-0">
  <div class="flex flex-wrap items-center justify-between gap-3 p-4 sm:p-5">
    <div class="min-w-0 flex-1 basis-64 space-y-1">
      <h2 class="pb-0 text-base font-semibold">Model aliases</h2>
      <p class="text-muted-foreground">Keep a stable model ID in your apps. Changes apply to the next request.</p>
    </div>
    <Button disabled={!!mode || busy || !$aliasCatalog || !choices.length} onclick={() => begin("create")}>
      <Plus /> Add alias
    </Button>
  </div>
  {#if $aliasLoadError}
    <div class="flex items-center gap-2 px-5 pb-4 text-destructive" role="alert">
      {$aliasLoadError} <Button variant="outline" onclick={loadAliases}>Retry</Button>
    </div>
  {:else if !$aliasCatalog}
    <p class="px-5 pb-5 text-muted-foreground" role="status">Loading aliases…</p>
  {/if}
  {#if aliases.size > 0}
    <div class="relative mx-4 mb-4 sm:mx-5 sm:max-w-sm">
      <Search class="pointer-events-none absolute top-2 left-3 size-4 text-muted-foreground" />
      <Input type="search" class="pl-9" bind:value={query} placeholder="Search aliases or targets" aria-label="Search aliases or targets" />
    </div>
  {/if}
  {#if stale && !busy}
    <div class="flex items-center justify-between gap-3 px-5 pb-4 text-[var(--warning-text)]" role="alert">
      This alias changed while you were editing it.
      <Button variant="outline" onclick={() => begin(null)}>Dismiss</Button>
    </div>
  {/if}
  {#if status}<p role="status" class="px-5 pb-4 text-primary wrap-anywhere">{status}</p>{/if}
  {#if error && !mode}<p role="alert" class="px-5 pb-4 text-destructive wrap-anywhere">{error}</p>{/if}
  {#if mode === "create"}{@render editor()}{/if}
  {#if $aliasCatalog && !aliases.size && !mode}
    <p class="border-t px-5 py-6 text-muted-foreground">
      {choices.length ? "No aliases yet. Add a name like fancylm:text:large and choose its target." : "Add a model or connect a peer before creating an alias."}
    </p>
  {:else if aliases.size && !visible.length}
    <p class="border-t px-5 py-6 text-muted-foreground">No aliases match your search.</p>
  {/if}
  <ul class="divide-y border-t">
    {#each visible as [id, model] (id)}
      {@const option = targets.get(model)}
      <li>
        {#if !stale && original?.name === id && mode === "edit"}
          {@render editor()}
        {:else if !stale && original?.name === id && mode === "delete"}
          <div class="flex flex-wrap items-center gap-3 bg-destructive/5 p-4 sm:p-5">
            <div class="flex-1 basis-56">
              <p class="font-semibold wrap-anywhere">Delete {id}?</p>
              <p class="text-muted-foreground">Clients using this alias will lose access through this name. The model stays available.</p>
              {#if error}<p role="alert" class="mt-2 text-destructive wrap-anywhere">{error}</p>{/if}
            </div>
            <Button variant="outline" disabled={busy} onclick={() => begin(null)}>Cancel</Button>
            <Button variant="destructive" disabled={busy} onclick={() => save(original)}>Delete alias</Button>
          </div>
        {:else}
          <div class="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1 px-4 py-4 hover:bg-muted/30 sm:px-5 md:grid-cols-[minmax(0,2fr)_auto_minmax(0,3fr)_auto]">
            <div class="min-w-0">
              <div class="flex items-center gap-1">
                <code class="font-semibold wrap-anywhere">{id}</code>
                <Button variant="ghost" size="icon-sm" class="text-muted-foreground" aria-label={"Copy " + id} title="Copy alias" onclick={() => copy(id)}><Copy /></Button>
              </div>
              {#if Object.hasOwn(pins, id)}
                <p class="text-xs text-[var(--warning-text)]">Overridden by {$activeProfile}</p>
              {:else if defaults.has(id)}
                <p class="text-xs text-muted-foreground">{model === defaults.get(id) ? "YAML" : "Overrides YAML"}</p>
              {/if}
            </div>
            <ArrowRight class="hidden size-4 text-muted-foreground md:block" />
            <div class="col-start-1 row-start-2 flex min-w-0 items-center gap-2 md:col-auto md:row-auto">
              <ArrowRight class="size-4 shrink-0 text-muted-foreground md:hidden" />
              <div class="min-w-0">
                <p class="wrap-anywhere">{model}</p>
                <p class="text-xs text-muted-foreground wrap-anywhere">{option?.name || option?.group || "Outside current catalog"}</p>
              </div>
            </div>
            <div class="col-start-2 row-span-2 row-start-1 flex items-center gap-1 md:col-auto md:row-auto">
              <Button variant="outline" size="sm" disabled={busy || !!mode} aria-label={"Edit " + id} onclick={() => begin("edit", { name: id, target: model })}><Pencil /> Edit</Button>
              <Button variant="ghost" size="icon" class="text-muted-foreground hover:text-destructive" disabled={busy || !!mode} title="Delete alias" aria-label={"Delete " + id} onclick={() => begin("delete", { name: id, target: model })}><Trash2 /></Button>
            </div>
          </div>
        {/if}
      </li>
    {/each}
  </ul>
  {#if removed.length}
    <details class="border-t px-5 py-4">
      <summary class="cursor-pointer font-medium text-muted-foreground">Removed YAML aliases ({removed.length})</summary>
      {#each removed as [id, model] (id)}
        <div class="mt-3 flex items-center justify-between gap-2">
          <span class="min-w-0 wrap-anywhere">{id} → {model}</span>
          <Button variant="outline" size="sm" disabled={busy || !!mode} onclick={() => save(undefined, { name: id, target: model })}><RotateCcw /> Restore</Button>
        </div>
      {/each}
    </details>
  {/if}
</Card.Root>
