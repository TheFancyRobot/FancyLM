<script lang="ts">
  import { Button } from "$lib/components/ui/button/index.js";
  import { FolderOpen, Plus, X } from "@lucide/svelte";
  import { apiUrl } from "../lib/apiPath";

  type Directory = { path: string; engine: "llama.cpp" | "vllm" | "sglang" };
  type Library = { directories: Directory[]; found: number };

  let expanded = $state(false);
  let directories = $state<Directory[]>([]);
  let loaded = $state(false);
  let busy = $state(false);
  let error = $state("");
  let status = $state("");

  async function request(save: boolean) {
    busy = true;
    error = status = "";
    try {
      const res = await fetch(apiUrl("/api/model-library"), save ? {
        method: "PUT", headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ directories }),
      } : {});
      if (!res.ok) throw new Error((await res.text()).trim() || "Unable to read model directories");
      const library: Library = await res.json();
      directories = library.directories;
      loaded = true;
      if (save) status = `Saved. Found ${library.found} model${library.found === 1 ? "" : "s"} in these directories.`;
    } catch (e) {
      error = e instanceof Error ? e.message : String(e);
    } finally {
      busy = false;
    }
  }

  function toggle() {
    expanded = !expanded;
    if (expanded && !busy) void request(false);
  }
</script>

<div class="border-t">
  <button type="button" class="text-muted-foreground hover:text-foreground flex w-full items-center gap-2 px-4 py-2.5 text-sm font-medium" aria-expanded={expanded} onclick={toggle}>
    <FolderOpen class="size-4" /> Model directories
  </button>
  {#if expanded}
    <form class="grid gap-3 px-4 pb-4" onsubmit={(event) => { event.preventDefault(); void request(true); }}>
      <p class="text-muted-foreground text-sm">Scan server directories for GGUF files or local safetensors checkpoints. Models load on request.</p>
      {#if loaded}
        {#each directories as dir, i}
          <div class="flex flex-wrap items-end gap-2">
            <label class="grid min-w-40 flex-1 gap-1 text-xs font-medium">Server directory
              <input bind:value={dir.path} required disabled={busy} placeholder="/data/models" class="bg-background h-9 rounded-md border px-2.5 font-mono text-sm" />
            </label>
            <label class="grid gap-1 text-xs font-medium">Engine
              <select bind:value={dir.engine} disabled={busy} class="bg-background h-9 rounded-md border px-2 text-sm">
                <option value="llama.cpp">llama.cpp</option><option value="vllm">vLLM</option><option value="sglang">SGLang</option>
              </select>
            </label>
            <Button type="button" variant="ghost" size="sm" disabled={busy} aria-label={'Remove ' + (dir.path || 'directory ' + (i + 1))} onclick={() => directories.splice(i, 1)}><X class="size-4" /></Button>
          </div>
        {/each}
        <div class="flex flex-wrap gap-2">
          <Button type="button" variant="outline" size="sm" disabled={busy} onclick={() => directories.push({path: "", engine: "llama.cpp"})}><Plus class="size-4" /> Add directory</Button>
          <Button type="submit" size="sm" disabled={busy}>{busy ? "Scanning…" : "Save and scan"}</Button>
        </div>
      {:else if busy}<p role="status" class="text-sm">Loading directories…</p>
      {:else}<Button variant="outline" size="sm" type="button" onclick={() => request(false)}>Retry</Button>{/if}
      {#if error}<p role="alert" class="text-destructive text-sm">{error}</p>{/if}
      {#if status}<p role="status" class="text-muted-foreground text-sm">{status}</p>{/if}
    </form>
  {/if}
</div>
