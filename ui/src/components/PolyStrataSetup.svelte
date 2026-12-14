<script lang="ts">
  import { onDestroy } from "svelte";
  import { Boxes, ChevronDown, Check, Loader2, RefreshCw, Cpu } from "@lucide/svelte";
  import { Button } from "$lib/components/ui/button/index.js";
  import { apiUrl } from "../lib/apiPath";

  type Model = {
    name: string; download: boolean; enabled: boolean; prepared: boolean;
    draft: boolean; shards: number;
  };
  type Setup = {
    available: string; installed?: string; cards: string[]; variant: string;
    issue: string; models: Model[]; busy: boolean; stage: string; failure: string;
    keyRequired: boolean; running: number; inspectionError?: string;
  };
  let expanded = $state(false);
  let loading = $state(false);
  let status = $state<Setup>();
  let error = $state("");
  let key = $state("");
  let confirmation = $state<{ action: string; label: string; note: string; model?: string }>();
  let timer: ReturnType<typeof setTimeout>;
  const controller = new AbortController();
  let enabled = $derived(status?.models?.filter(m => m.enabled).length ?? 0);
  let locked = $derived(loading || !!(status?.keyRequired && !key));

  onDestroy(() => { clearTimeout(timer); controller.abort(); });

  async function request(action = "", model?: string) {
    clearTimeout(timer);
    error = "";
    loading = true;
    confirmation = undefined;
    try {
      const url = apiUrl("/api/polystrata");
      if (action) {
        const response = await fetch(url, {
          method: "POST", signal: controller.signal,
          headers: { "Content-Type": "application/json", "X-FancyLM-Model-Editor-Key": key },
          body: JSON.stringify({ action, model }),
        });
        if (!response.ok) throw new Error((await response.text()).trim() || "Setup failed");
      }
      const res = await fetch(url, { signal: controller.signal });
      if (!res.ok) throw new Error((await res.text()).trim() || "Unable to check setup");
      const next: Setup = await res.json();
      status = next.busy && status ? { ...status, ...next } : next;
      if (next.busy && expanded) timer = setTimeout(() => request(), 1800);
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    } finally { loading = false; }
  }

  function toggle() {
    expanded = !expanded;
    if (expanded && !loading) void request();
    if (!expanded) { clearTimeout(timer); key = ""; confirmation = undefined; }
  }
</script>

<div class="border-t">
  <button type="button" class="text-muted-foreground hover:text-foreground flex w-full items-center gap-2 px-4 py-2.5 text-sm font-medium"
    aria-expanded={expanded} onclick={toggle}>
    <Boxes class="size-4" /> PolyStrata
    <span class="text-xs font-normal">{status?.busy ? "Setting up" : status?.installed ? "Installed" : "Optional runtime"}</span>
    <ChevronDown class={expanded ? "ml-auto size-4 rotate-180" : "ml-auto size-4"} />
  </button>
  {#if expanded}
    <section aria-label="PolyStrata setup" class="mx-4 mb-4 grid gap-3 text-sm">
      <div class="flex flex-wrap items-start justify-between gap-2">
        <div class="grid gap-1">
          <h3 class="font-semibold">PolyStrata for Qwen3.8 Flash Next</h3>
          <p class="text-muted-foreground max-w-prose">Run the UD-Q4_K_XL model with multi-token prediction on Linux Docker. Setup leaves manually configured profiles alone.</p>
        </div>
        <Button size="sm" variant="ghost" disabled={loading} onclick={() => request()}>
          <RefreshCw class="size-3.5" /> Check again
        </Button>
      </div>
      {#if error}<p role="alert" class="text-destructive">{error}</p>{/if}
      {#if status?.keyRequired}
        <label class="grid max-w-sm gap-1 text-xs font-medium">Model editor key
          <input class="bg-background h-9 rounded-md border px-3" type="password" autocomplete="off" bind:value={key} />
        </label>
      {/if}
      {#if status?.busy}
        <div class="bg-muted flex flex-wrap items-center gap-3 rounded-md p-3" role="status">
          <Loader2 class="size-4 animate-spin" />{status.stage}
          <Button size="sm" variant="outline" class="ml-auto" disabled={locked} onclick={() => request("cancel")}>Cancel setup</Button>
        </div>
      {:else if status}
        {#if status.failure || status.inspectionError}
          <p role="alert" class="text-destructive">{status.failure || status.inspectionError}</p>
        {/if}
        <div class="divide-y rounded-lg border">
          <div class="flex flex-wrap items-center gap-3 p-3">
            <Cpu class="text-muted-foreground size-4" />
            <div class="grid flex-1 gap-1">
              <span class="font-medium">{status.cards.length} GPU{status.cards.length === 1 ? "" : "s"} detected</span>
              <span class="text-muted-foreground text-xs">{[...new Set(status.cards)].join(", ")} {status.variant}</span>
              {#if status.issue}<span class="text-amber-700 dark:text-amber-400">{status.issue}</span>{/if}
            </div>
          </div>
          <div class="flex flex-wrap items-center gap-3 p-3">
            <div class="min-w-44 flex-1">
              <p class="font-medium">{status.installed ? "Installed" : "Available"} · {status.installed || status.available}</p>
              <p class="text-muted-foreground text-xs">{status.installed ? enabled + " managed models enabled" : "Includes Python, the server and GPU engine. Model weights are separate."}</p>
            </div>
            {#if status.installed}
              <Button size="sm" variant="outline" disabled={locked || !!enabled || !!status.issue}
                onclick={() => confirmation = {action:"update", label:status?.installed === status?.available ? "Reinstall" : "Update", note:"Install the verified release in a new volume and copy prepared files. Allow enough disk space for a second copy."}}>
                {status.installed === status.available ? "Reinstall" : "Update to " + status.available}
              </Button>
              <Button size="sm" variant="ghost" class="text-destructive" disabled={locked || !!enabled}
                onclick={() => confirmation = {action:"remove", label:"Remove runtime", note:"Delete the managed runtime, downloaded weights, MTP and generated packs. Your original catalog files and manual installations stay untouched."}}>
                Remove
              </Button>
            {:else}
              <Button size="sm" disabled={locked || !!status.issue} onclick={() => request("install")}>Install runtime</Button>
            {/if}
          </div>
        </div>
        {#if status.installed}
          <div>
            <h4 class="font-medium">Model engine</h4>
            <p class="text-muted-foreground text-xs">PolyStrata uses automatic GPU placement, text input and a 128K default context. Adjust the split and context in Configure.</p>
            {#if enabled}<p class="text-muted-foreground text-xs">Disable managed models before updating or removing the runtime.</p>{/if}
            {#if status.running}<p class="mt-1 text-xs">Wait for all local workers to unload before switching engines. Check again when idle.</p>{/if}
          </div>
          <div class="divide-y">
            {#each status.models as m (m.name)}
              <div class="flex flex-wrap items-center gap-2 py-3">
                <div class="min-w-0 basis-56 grow">
                  <p class="font-medium wrap-anywhere">{m.download ? "Qwen3.8 Flash Next · UD-Q4_K_XL" : m.name}</p>
                  <p class="text-muted-foreground text-xs">{m.download ? "Managed download" : "Local GGUF"} · {m.shards}/4 shards · {m.draft ? "MTP found" : "MTP download needed"}</p>
                </div>
                {#if m.enabled}
                  <span class="flex items-center gap-1 text-xs"><Check class="size-4"/> PolyStrata</span>
                  <Button variant="outline" size="sm" disabled={locked || !!status.running} onclick={() => request("disable",m.name)}>{m.download ? "Disable" : "Restore llama.cpp"}</Button>
                {:else if m.prepared}
                  <Button size="sm" disabled={locked || !!status.running || !!status.issue || !m.draft || m.shards !== 4} onclick={() => request("enable",m.name)}>Use PolyStrata</Button>
                {:else}
                  <Button size="sm" variant="outline" disabled={locked || !!status.inspectionError || (!m.download && m.shards !== 4)}
                    onclick={() => confirmation = {action:"prepare",model:m.name,label:m.download ? "Download and prepare" : "Start preparation",note:(m.download ? "Download 111.3 GB from Unsloth on Hugging Face. " : "Read the existing four GGUF shards. ") + "Allow 1.5 GB for the pack." + (m.draft ? " Reuse the MTP pack." : " Allow another 6 GB to fetch and convert the Qwen draft tensors.")}}>
                    {m.download ? "Download · 111.3 GB" : "Prepare model"}
                  </Button>
                {/if}
              </div>
            {/each}
          </div>
        {/if}
        {#if confirmation}
          {@const item = confirmation}
          <div role="group" aria-label="Confirm setup" class="bg-muted flex flex-wrap items-center gap-2 rounded-lg p-3">
            <p class="basis-64 grow">{item.note}</p>
            <Button size="sm" variant="outline" onclick={() => confirmation = undefined}>Cancel</Button>
            <Button size="sm" variant={item.action === "remove" ? "destructive" : "default"} disabled={locked} onclick={() => request(item.action,item.model)}>{item.label}</Button>
          </div>
        {/if}
      {:else if loading}
        <p role="status">Checking hardware and runtime…</p>
      {/if}
    </section>
  {/if}
</div>
