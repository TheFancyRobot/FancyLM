<script lang="ts">
  import { Cpu, Info, MessageSquare, Monitor, Moon, Palette, Sun } from "@lucide/svelte";
  import { connectionState, themeName, themeMode, themes } from "../stores/theme";
  import { versionInfo } from "../stores/api";
  import { showCapabilityTags } from "../stores/modelDisplay";
  import { showGenerationStats } from "../stores/generationStats";
  import * as Select from "$lib/components/ui/select/index.js";
  import * as Switch from "$lib/components/ui/switch/index.js";
  import * as Label from "$lib/components/ui/label/index.js";

  const modes = [
    { value: "light", label: "Light", icon: Sun },
    { value: "dark", label: "Dark", icon: Moon },
    { value: "system", label: "System", icon: Monitor },
  ] as const;

  let themeLabel = $derived(themes.find((theme) => theme.value === $themeName)?.label ?? "Default");
  let buildInfo = $derived([
    { label: "Event stream", value: $connectionState },
    { label: "Version", value: $versionInfo?.version },
    { label: "Commit", value: $versionInfo?.commit?.substring(0, 7) },
    { label: "Build date", value: $versionInfo?.build_date },
  ]);
</script>

<div class="grid max-w-6xl items-start gap-4 pb-6 xl:grid-cols-[minmax(0,1.55fr)_minmax(16rem,1fr)]">
  <div class="space-y-4">
    <section class="workspace-panel overflow-hidden" aria-labelledby="appearance-heading">
      <div class="flex items-center gap-2 border-b px-4 py-3 sm:px-5">
        <Palette class="size-4 text-chart-2" aria-hidden="true" />
        <h2 id="appearance-heading" class="pb-0 text-base font-semibold">Appearance</h2>
      </div>
      <div class="space-y-4 px-4 py-4 sm:px-5">
        <fieldset>
          <legend class="mb-2 text-sm font-medium">Color mode</legend>
          <div class="grid grid-cols-3 gap-2">
            {#each modes as mode (mode.value)}
              <label class="cursor-pointer">
                <input class="peer sr-only" type="radio" name="theme-mode" value={mode.value} bind:group={$themeMode} />
                <span class="flex min-h-18 flex-col items-center justify-center gap-1.5 rounded-lg border bg-background px-2 py-2 text-xs font-medium text-muted-foreground hover:bg-muted peer-checked:border-primary peer-checked:bg-accent peer-checked:text-accent-foreground peer-focus-visible:ring-2 peer-focus-visible:ring-ring sm:text-sm">
                  <mode.icon class="size-4" aria-hidden="true" />
                  {mode.label}
                </span>
              </label>
            {/each}
          </div>
        </fieldset>

        <div class="flex flex-wrap items-center justify-between gap-3 border-t pt-4">
          <div>
            <p class="text-sm font-medium">Color palette</p>
            <p class="text-sm text-muted-foreground">Applies in both light and dark mode.</p>
          </div>
          <Select.Root
            type="single"
            value={$themeName}
            onValueChange={(value) => value && themeName.set(value as typeof $themeName)}
          >
            <Select.Trigger class="w-40" aria-label="Color palette">{themeLabel}</Select.Trigger>
            <Select.Content>
              {#each themes as theme (theme.value)}
                <Select.Item value={theme.value}>{theme.label}</Select.Item>
              {/each}
            </Select.Content>
          </Select.Root>
        </div>
      </div>
    </section>

    <section class="workspace-panel divide-y" aria-labelledby="display-heading">
      <div class="flex items-center gap-2 px-4 py-3 sm:px-5">
        <Monitor class="size-4 text-chart-2" aria-hidden="true" />
        <h2 id="display-heading" class="pb-0 text-base font-semibold">Display</h2>
      </div>
      <div class="flex items-center gap-3 px-4 py-4 sm:px-5">
        <Cpu class="size-4 shrink-0 text-muted-foreground max-sm:hidden" aria-hidden="true" />
        <div class="min-w-0 flex-1">
          <Label.Root for="show-capability-tags" class="text-sm font-medium">Model capability tags</Label.Root>
          <p id="capability-help" class="mt-1 text-sm text-muted-foreground">Show details like vision and tool support in the model list.</p>
        </div>
        <Switch.Root
          id="show-capability-tags"
          aria-describedby="capability-help"
          checked={$showCapabilityTags}
          onCheckedChange={(value) => showCapabilityTags.set(value)}
        />
      </div>
      <div class="flex items-center gap-3 px-4 py-4 sm:px-5">
        <MessageSquare class="size-4 shrink-0 text-muted-foreground max-sm:hidden" aria-hidden="true" />
        <div class="min-w-0 flex-1">
          <Label.Root for="show-generation-stats" class="text-sm font-medium">Generation stats</Label.Root>
          <p id="generation-help" class="mt-1 text-sm text-muted-foreground">Show tokens, time, and speed under Playground and Help responses.</p>
        </div>
        <Switch.Root
          id="show-generation-stats"
          aria-describedby="generation-help"
          checked={$showGenerationStats}
          onCheckedChange={(value) => showGenerationStats.set(value)}
        />
      </div>
    </section>
  </div>

  <section class="workspace-panel min-w-0" aria-labelledby="build-heading">
    <div class="flex items-center gap-2 border-b px-4 py-3 sm:px-5">
      <Info class="size-4 text-chart-2" aria-hidden="true" />
      <h2 id="build-heading" class="pb-0 text-base font-semibold">Build information</h2>
    </div>
    <dl class="divide-y px-4 text-sm sm:px-5">
      {#each buildInfo as entry (entry.label)}
        <div class="flex justify-between gap-4 py-3">
          <dt class="text-muted-foreground">{entry.label}</dt>
          <dd class="min-w-0 break-words text-right font-medium tabular-nums">{entry.value || "Unknown"}</dd>
        </div>
      {/each}
    </dl>
  </section>
</div>
