<script lang="ts">
  import { onMount } from "svelte";
  import { getHardware } from "../stores/api";
  import type { HardwareAccelerator, HardwareSnapshot } from "../lib/types";
  import { formatCapacity } from "../lib/format";
  import { copyText } from "../lib/clipboard";
  import { Check, Copy } from "@lucide/svelte";
  import { Button } from "$lib/components/ui/button/index.js";
  import { Tabs, TabsContent, TabsList, TabsTrigger } from "$lib/components/ui/tabs/index.js";

  let hardware = $state<HardwareSnapshot | null>(null);
  let loading = $state(true);
  let error = $state("");
  let copied = $state(false);

  onMount(async () => {
    try {
      hardware = await getHardware();
    } catch (cause) {
      error = cause instanceof Error ? cause.message : "Hardware detection unavailable";
    } finally {
      loading = false;
    }
  });

  function shown(value: string | number | null | undefined): string {
    return value === null || value === undefined || value === "" ? "Not detected" : String(value);
  }

  function titleCase(value: string): string {
    return value.replaceAll("_", " ").replace(/\b\w/g, (letter) => letter.toUpperCase());
  }

  function osLabel(snapshot: HardwareSnapshot): string {
    return [snapshot.operating_system.name ?? titleCase(snapshot.operating_system.family), snapshot.operating_system.version]
      .filter(Boolean)
      .join(" ");
  }

  function systemLabel(snapshot: HardwareSnapshot): string {
    const device = [snapshot.system.vendor, snapshot.system.model].filter(Boolean).join(" ");
    if (!device) return "Not detected";
    return snapshot.system.family ? `${device} (${snapshot.system.family})` : device;
  }

  function acceleratorTitle(accelerator: HardwareAccelerator): string {
    return accelerator.model ?? `${titleCase(accelerator.kind)} ${accelerator.index + 1}`;
  }

  function environmentLabel(snapshot: HardwareSnapshot): string {
    return `${titleCase(snapshot.environment.kind)}${snapshot.environment.name ? ` (${snapshot.environment.name})` : ""}${snapshot.environment.version ? ` ${snapshot.environment.version}` : ""}`;
  }

  function driverLabel(accelerator: HardwareAccelerator): string {
    return accelerator.driver
      ? [accelerator.driver.name, accelerator.driver.version].filter(Boolean).join(" ") || "Not detected"
      : "Not detected";
  }

  function powerLabel(accelerator: HardwareAccelerator): string {
    if (accelerator.power_limit_watts !== null) return `${accelerator.power_limit_watts} W`;
    if (accelerator.nominal_power_watts !== null) return `${accelerator.nominal_power_watts} W (nominal SoC)`;
    return "Not detected";
  }

  function acceleratorSummary(accelerator: HardwareAccelerator): string[] {
    return [
      `Accelerator ${accelerator.index + 1}: ${acceleratorTitle(accelerator)}`,
      `  Type: ${titleCase(accelerator.kind)}`,
      `  Vendor: ${shown(accelerator.vendor)}`,
      `  Architecture: ${shown(accelerator.architecture)}`,
      `  Memory: ${accelerator.memory.capacity_bytes ? formatCapacity(accelerator.memory.capacity_bytes) : "Not detected"} (${titleCase(accelerator.memory.kind)})`,
      `  Driver: ${driverLabel(accelerator)}`,
      `  Power: ${powerLabel(accelerator)}`,
    ];
  }

  function hardwareSummary(snapshot: HardwareSnapshot): string {
    const acceleratorLines = snapshot.accelerators.length === 0
      ? ["No accelerators were detected or exposed to this process."]
      : snapshot.accelerators.flatMap((accelerator, index) => [
          ...(index > 0 ? [""] : []),
          ...acceleratorSummary(accelerator),
        ]);

    return [
      "Hardware Summary",
      "",
      "System",
      `  Operating System: ${osLabel(snapshot)}`,
      `  Device: ${systemLabel(snapshot)}`,
      `  Kernel: ${shown(snapshot.operating_system.kernel)}`,
      `  Architecture: ${snapshot.architecture.name}`,
      `  Environment: ${environmentLabel(snapshot)}`,
      `  System Memory: ${formatCapacity(snapshot.memory.capacity_bytes)}`,
      "",
      "CPU",
      `  Model: ${shown(snapshot.cpu.model)}`,
      `  Vendor: ${shown(snapshot.cpu.vendor)}`,
      `  Sockets: ${shown(snapshot.cpu.socket_count)}`,
      `  Physical Cores: ${shown(snapshot.cpu.physical_core_count)}`,
      `  Logical Threads: ${shown(snapshot.cpu.logical_thread_count)}`,
      "",
      `Accelerators (${snapshot.accelerators.length})`,
      ...acceleratorLines,
    ].join("\n");
  }

  let summary = $derived(hardware ? hardwareSummary(hardware) : "");

  async function copySummary() {
    if (await copyText(summary)) {
      copied = true;
      window.setTimeout(() => (copied = false), 2000);
    }
  }
</script>

<div class="space-y-4 pb-6">
  {#if loading}
    <div class="workspace-panel p-6 text-sm text-muted-foreground" role="status">Loading hardware profile…</div>
  {:else if error || !hardware}
    <div class="workspace-panel border-destructive/40 p-6">
      <h2 class="pb-0 text-base font-semibold">Hardware detection unavailable</h2>
      <p class="mt-1 text-sm text-muted-foreground">{error || "No hardware snapshot was captured at startup."}</p>
    </div>
  {:else}
    <Tabs value="overview">
      <TabsList variant="line" class="workspace-tablist w-full justify-start">
        <TabsTrigger value="overview">Overview</TabsTrigger>
        <TabsTrigger value="summary">Text summary</TabsTrigger>
      </TabsList>

      <TabsContent value="overview" class="mt-4">
        <div class="grid gap-4 lg:grid-cols-2">
          <section class="workspace-panel p-4 sm:p-5">
            <h2 class="mb-3 border-b pb-3 text-base font-semibold">System</h2>
            <dl class="grid grid-cols-[minmax(6rem,auto)_minmax(0,1fr)] gap-x-4 gap-y-2 text-sm [&>dd]:break-words">
              <dt class="text-muted-foreground">Operating System</dt><dd>{osLabel(hardware)}</dd>
              <dt class="text-muted-foreground">Device</dt><dd>{systemLabel(hardware)}</dd>
              <dt class="text-muted-foreground">Kernel</dt><dd>{shown(hardware.operating_system.kernel)}</dd>
              <dt class="text-muted-foreground">Architecture</dt><dd>{hardware.architecture.name}</dd>
              <dt class="text-muted-foreground">Environment</dt><dd>{environmentLabel(hardware)}</dd>
              <dt class="text-muted-foreground">System Memory</dt><dd>{formatCapacity(hardware.memory.capacity_bytes)}</dd>
            </dl>
          </section>

          <section class="workspace-panel p-4 sm:p-5">
            <h2 class="mb-3 border-b pb-3 text-base font-semibold">CPU</h2>
            <dl class="grid grid-cols-[minmax(6rem,auto)_minmax(0,1fr)] gap-x-4 gap-y-2 text-sm [&>dd]:break-words">
              <dt class="text-muted-foreground">Model</dt><dd>{shown(hardware.cpu.model)}</dd>
              <dt class="text-muted-foreground">Vendor</dt><dd>{shown(hardware.cpu.vendor)}</dd>
              <dt class="text-muted-foreground">Sockets</dt><dd>{shown(hardware.cpu.socket_count)}</dd>
              <dt class="text-muted-foreground">Physical Cores</dt><dd>{shown(hardware.cpu.physical_core_count)}</dd>
              <dt class="text-muted-foreground">Logical Threads</dt><dd>{shown(hardware.cpu.logical_thread_count)}</dd>
            </dl>
          </section>
        </div>

        <section class="workspace-panel mt-4 p-4 sm:p-5">
          <div class="mb-3 flex items-baseline justify-between gap-4">
            <h2 class="pb-0 text-base font-semibold">Accelerators</h2>
            <span class="text-xs text-muted-foreground">{hardware.accelerators.length} detected</span>
          </div>
          {#if hardware.accelerators.length === 0}
            <p class="text-sm text-muted-foreground">No accelerators were detected or exposed to this process.</p>
          {:else}
            <div class="grid gap-3 lg:grid-cols-2 2xl:grid-cols-3">
              {#each hardware.accelerators as accelerator (accelerator.index)}
                <article class="rounded-md border bg-muted/20 p-3">
                  <div class="mb-3">
                    <h3 class="pb-0 text-sm font-semibold">{acceleratorTitle(accelerator)}</h3>
                    <p class="text-xs text-muted-foreground">{shown(accelerator.vendor)} · {titleCase(accelerator.kind)}</p>
                  </div>
                  <dl class="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1.5 text-sm">
                    <dt class="text-muted-foreground">Architecture</dt><dd>{shown(accelerator.architecture)}</dd>
                    <dt class="text-muted-foreground">Memory</dt>
                    <dd>{accelerator.memory.capacity_bytes ? formatCapacity(accelerator.memory.capacity_bytes) : "Not detected"} ({titleCase(accelerator.memory.kind)})</dd>
                    <dt class="text-muted-foreground">Driver</dt><dd>{driverLabel(accelerator)}</dd>
                    <dt class="text-muted-foreground">Power</dt>
                    <dd>{powerLabel(accelerator)}</dd>
                  </dl>
                </article>
              {/each}
            </div>
          {/if}
        </section>
      </TabsContent>

      <TabsContent value="summary" class="mt-4">
        <section class="workspace-panel p-4 sm:p-5">
          <div class="mb-3 flex items-center justify-between gap-4">
            <p class="text-sm text-muted-foreground">Plain text formatted for sharing in bug reports and support requests.</p>
            <Button variant="outline" size="sm" onclick={copySummary} title="Copy hardware summary">
              {#if copied}
                <Check /> Copied
              {:else}
                <Copy /> Copy
              {/if}
            </Button>
          </div>
          <textarea
            class="min-h-112 w-full resize-y rounded-md border bg-muted/20 p-3 font-mono text-sm leading-5"
            aria-label="Hardware text summary"
            readonly
            value={summary}
          ></textarea>
        </section>
      </TabsContent>
    </Tabs>
  {/if}
  <p class="text-xs text-muted-foreground">
    Hardware detection is experimental. <a class="underline hover:text-foreground" href="https://github.com/mostlygeek/llama-swap/issues/977">Share feedback</a>.
  </p>
</div>
