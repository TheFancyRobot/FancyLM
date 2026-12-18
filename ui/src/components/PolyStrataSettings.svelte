<script lang="ts">
  import type { PolyStrataSplit } from "../lib/placement";

  let { engine, defaults, value = $bindable(), disabled }: {
    engine: string;
    defaults: PolyStrataSplit;
    value: PolyStrataSplit | undefined;
    disabled: boolean;
  } = $props();

  function describe(split: PolyStrataSplit) {
    const { gpuCount, minGpuCount, vramMiB } = split;
    const count = gpuCount
      ? minGpuCount ? `${minGpuCount}–${gpuCount} GPUs` : `${gpuCount} GPU${gpuCount === 1 ? "" : "s"}`
      : minGpuCount ? `Automatic, minimum ${minGpuCount}` : "Automatic";
    return vramMiB ? `${count}, ${vramMiB} MiB per GPU` : count;
  }

  type Mode = "configured" | "auto" | "fixed" | "range";
  function modeOf(split?: PolyStrataSplit): Mode {
    if (!split) return "configured";
    if (!split.gpuCount) return "auto";
    return split.minGpuCount ? "range" : "fixed";
  }

  let mode = $state<Mode>(modeOf(value));
  function changeMode(next: Mode) {
    mode = next;
    const previous = value ?? defaults;
    if (next === "configured") {
      value = undefined;
    } else if (next === "auto") {
      value = {};
    } else {
      value = {
        gpuCount: previous.gpuCount ?? previous.minGpuCount ?? 1,
        minGpuCount: next === "range" ? previous.minGpuCount ?? 1 : undefined,
        vramMiB: previous.vramMiB,
      };
    }
  }
  const control = "w-full min-w-0 rounded-md border border-input bg-background px-3 py-2 text-sm font-normal text-foreground";
</script>

<fieldset disabled={disabled} class="grid min-w-0 gap-3 rounded-lg border p-3">
  <legend class="px-1 text-sm font-medium">{engine} GPU placement</legend>
  <label class="grid min-w-0 gap-1.5 text-sm font-medium">
    GPU selection
    <select class={control} value={mode} onchange={(event) => changeMode(event.currentTarget.value as Mode)}>
      <option value="configured">Use configured settings</option>
      <option value="auto">Automatic</option>
      <option value="fixed">Fixed count</option>
      <option value="range">Range</option>
    </select>
  </label>
  <p class="text-xs text-muted-foreground">
    {#if mode === "configured"}Configured default is {describe(defaults)}.
    {:else if mode === "auto"}Choose the smallest split that fits the model and context. Use available RAM for offload if needed.
    {:else if mode === "fixed"}Wait for exactly this many eligible GPUs.
    {:else}Use the most GPUs available within this range.
    {/if}
  </p>
  {#if value}
    <div class="grid min-w-0 grid-cols-1 gap-3 sm:grid-cols-2">
      {#if mode !== "fixed"}
        <label class="grid gap-1.5 text-xs font-medium">
          Minimum GPUs
          <input class={control} type="number" min="1" step="1" max={value.gpuCount} required={mode === "range"}
            placeholder="Automatic" bind:value={value.minGpuCount} />
        </label>
      {/if}
      {#if mode !== "auto"}
        <label class="grid gap-1.5 text-xs font-medium">
          {mode === "range" ? "Maximum GPUs" : "GPU count"}
          <input class={control} type="number" min={value.minGpuCount ?? 1} step="1" required bind:value={value.gpuCount} />
        </label>
      {/if}
      <label class="grid gap-1.5 text-xs font-medium">
        VRAM per GPU (MiB)
        <input class={control} type="number" min="1" step="1" placeholder="Automatic" bind:value={value.vramMiB} />
      </label>
    </div>
    <p class="text-xs text-muted-foreground">Leave VRAM blank for automatic sizing. The server reserve is added separately.</p>
  {/if}
  <p class="text-xs text-muted-foreground">Applies on the next load. Running workers keep their current split.</p>
</fieldset>
