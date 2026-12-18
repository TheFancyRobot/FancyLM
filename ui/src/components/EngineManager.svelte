<script lang="ts">
  import { onDestroy } from "svelte";
  import { ChevronDown, Cpu, Loader2, RefreshCw, Server } from "@lucide/svelte";
  import { Button } from "$lib/components/ui/button/index.js";
  import { apiUrl } from "../lib/apiPath";
  import type { Placement } from "../lib/placement";
  import ModelSettings from "./ModelSettings.svelte";
  import PolyStrataSetup from "./PolyStrataSetup.svelte";

  let { placement, onSaved }: { placement?: Placement; onSaved: () => void } = $props();
  type Engine = {
    name: string; family: string; image?: string; imageID?: string;
    state: "installed" | "missing" | "native" | "managed" | "unavailable";
    models: string[];
  };
  type Inventory = { engines: Engine[]; busy: boolean; stage: string; failure: string; keyRequired: boolean };
  const states = { installed: "Installed", missing: "Image missing", native: "Native", managed: "Managed", unavailable: "Docker unavailable" };
  let open = $state(false);
  let data = $state<Inventory>();
  let pending = $state<{ engine: Engine; action: "pull" | "remove" }>();
  let key = $state("");
  let loading = $state(false);
  let error = $state("");
  let timer: ReturnType<typeof setTimeout>;
  const controller = new AbortController();
  const url = apiUrl("/api/engines");
  onDestroy(() => { clearTimeout(timer); controller.abort(); });

  async function refresh(action?: string, engine?: Engine) {
    if (loading) return;
    clearTimeout(timer);
    loading = true;
    error = "";
    try {
      if (action) {
        const res = await fetch(url, {
          method: "POST", signal: controller.signal,
          headers: { "Content-Type": "application/json", "X-FancyLM-Model-Editor-Key": key },
          body: JSON.stringify({ action, name: engine?.name, imageID: engine?.imageID }),
        });
        if (!res.ok) throw new Error((await res.text()).trim() || "Engine operation failed");
        pending = undefined;
      }
      const res = await fetch(url, { signal: controller.signal });
      if (!res.ok) throw new Error("Unable to read engine inventory");
      data = await res.json();
      if (open && data?.busy) timer = setTimeout(() => refresh(), 2500);
    } catch (e) {
      error = e instanceof Error ? e.message : "Unable to check inference engines";
    } finally { loading = false; }
  }
  function toggle() {
    open = !open;
    pending = undefined;
    if (open) void refresh();
    else { key = ""; clearTimeout(timer); }
  }
</script>

<div class="border-t">
  <button type="button" class="text-muted-foreground hover:text-foreground flex w-full items-center gap-2 px-4 py-2.5 text-sm font-medium" onclick={toggle} aria-expanded={open}>
    <Server class="size-4" /> Inference engines
    <ChevronDown class={open ? "ml-auto size-4 rotate-180" : "ml-auto size-4"} />
  </button>
  {#if open}
    <section aria-label="Inference engines" class="mx-4 mb-4 grid min-w-0 gap-3 text-sm">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <span class="text-muted-foreground">Automatic selection checks the model, GPU backend and memory. Choose a model to pin its engine for the next load.</span>
        <Button variant="ghost" size="sm" disabled={loading} onclick={() => refresh()}>
          <RefreshCw class={loading ? "size-3.5 animate-spin" : "size-3.5"} /> Refresh
        </Button>
      </div>
      <details class="text-sm">
        <summary class="cursor-pointer font-medium">Engine preferences</summary>
        <dl class="mt-2 grid gap-x-4 gap-y-2 text-muted-foreground sm:grid-cols-[auto_1fr]">
          <dt class="font-medium text-foreground">AMD ROCm</dt><dd>Prepared PolyStrata profiles take priority for supported models.</dd>
          <dt class="font-medium text-foreground">NVIDIA CUDA</dt><dd>llama.cpp tries GPU memory first, then CPU offload and expert caching when supported.</dd>
          <dt class="font-medium text-foreground">ik_llama.cpp</dt><dd>Optional for single-slot GGUF generation. Select a configured runtime manually.</dd>
          <dt class="font-medium text-foreground">Intel OpenVINO</dt><dd>Automatic on Intel CPUs for configured Gemma 4 E2B IT QAT INT4 exports with OpenVINO 2026.5.1. Text chat only.</dd>
        </dl>
      </details>
      {#if data?.keyRequired && (pending || data.busy)}
        <label class="grid max-w-sm gap-1 text-xs">Model editor key
          <input class="bg-background h-9 rounded-md border px-3" type="password" autocomplete="off" bind:value={key} />
        </label>
      {/if}
      {#if error || data?.failure}<p role="alert" class="text-destructive wrap-anywhere">{error || data?.failure}</p>{/if}
      {#if data?.busy}
        <div class="flex flex-wrap items-center gap-2 rounded-md bg-muted p-3" role="status">
          <Loader2 class="size-4 animate-spin"/> {data.stage}
          <Button variant="outline" size="sm" class="ml-auto" disabled={loading || (data.keyRequired && !key)} onclick={() => refresh("cancel")}>Cancel</Button>
        </div>
      {/if}
      {#if data}
        <div class="min-w-0 divide-y rounded-lg border">
          {#each data.engines as e (e.name)}
            <div class="min-w-0 p-3">
              <div class="flex flex-wrap items-center gap-3">
                <Cpu class="text-muted-foreground size-4" />
                <div class="min-w-0 basis-48 grow">
                  <div class="flex flex-wrap items-center gap-2">
                    <span class="font-semibold wrap-anywhere">{e.name}</span>
                    <span class="rounded bg-muted px-1.5 py-0.5 text-xs">{states[e.state]}</span>
                  </div>
                  <p class="text-muted-foreground mt-1 text-xs wrap-anywhere">
                    {e.family === "llama.cpp" ? "GGUF · GPU and hybrid" : e.family === "xolotl" ? "Xolotl · DeepSeek V4.1" : e.family === "polystrata" ? "PolyStrata · MTP" : e.family + " · safetensors"}
                    {#if e.image} · {e.image}{#if e.imageID} · {e.imageID.slice(7,19)}{/if}{/if}
                  </p>
                </div>
                {#if e.state === "installed" || e.state === "missing"}
                  {#if !e.imageID || !e.image?.includes("@")}
                    <Button variant="outline" size="sm" disabled={loading || data.busy} onclick={() => pending = {engine:e,action:"pull"}}>{e.imageID ? "Update" : "Install"}</Button>
                  {/if}
                  {#if e.imageID && !e.models.length && data.keyRequired && !e.image?.includes("@") && e.image?.split("/").at(-1)?.includes(":")}
                    <Button variant="ghost" size="sm" class="text-destructive" disabled={loading || data.busy} onclick={() => pending = {engine:e,action:"remove"}}>Remove tag</Button>
                  {/if}
                {/if}
              </div>
              {#if pending?.engine.name === e.name}
                {@const intent = pending}
                <div role="group" aria-label="Confirm engine change" class="mt-3 flex flex-wrap items-center gap-2 rounded-md bg-muted p-3">
                  <p class="basis-60 grow text-xs wrap-anywhere">
                    {intent.action === "remove" ? "Remove this Docker tag from the host? Other applications may use it." : "Pull this image from its registry? The shared tag changes on this host. Running workers retain their current image."}
                    {intent.engine.image}
                  </p>
                  <Button variant="outline" size="sm" onclick={() => pending = undefined}>Cancel</Button>
                  <Button variant={intent.action === "remove" ? "destructive" : "default"} size="sm" disabled={loading || data.busy || (data.keyRequired && !key)}
                    onclick={() => refresh(intent.action,intent.engine)}>{intent.action === "remove" ? "Confirm removal" : "Pull image"}</Button>
                </div>
              {/if}
              {#if e.family === "xolotl" && e.models.length}
                <p class="mt-2 text-xs text-muted-foreground">Configure a compatible model below to select Xolotl. The worker prepares mounted GGUF shards on demand and keeps the originals unchanged.</p>
              {/if}
              {#if e.models.length}
                <details class="mt-2 text-xs">
                  <summary class="cursor-pointer text-muted-foreground hover:text-foreground">{e.models.length} associated model{e.models.length === 1 ? "" : "s"}</summary>
                  <div class="mt-1 divide-y">
                    {#each e.models as id (id)}
                      {@const runtime = placement?.models[id]}
                      <div class="flex items-center justify-between gap-2 py-1">
                        <span class="wrap-anywhere">{id}</span>
                        {#if runtime}
                          <ModelSettings {id} {runtime} onSaved={() => { onSaved(); void refresh(); }} />
                        {/if}
                      </div>
                    {/each}
                  </div>
                </details>
              {/if}
            </div>
          {:else}
            <p class="p-3 text-muted-foreground">No managed models yet. Scan a model directory or set up PolyStrata below.</p>
          {/each}
        </div>
      {/if}
    </section>
    <PolyStrataSetup />
  {/if}
</div>
