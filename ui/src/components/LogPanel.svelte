<script lang="ts">
  import { persistentStore } from "../stores/persistent";
  import { isDarkMode } from "../stores/theme";
  import { ansiToHtml } from "../lib/ansi";
  import { ArrowDown, CircleX, Search, SearchX, Terminal, Type, WrapText } from "@lucide/svelte";
  import { Button } from "$lib/components/ui/button/index.js";
  import { Input } from "$lib/components/ui/input/index.js";
  import * as Card from "$lib/components/ui/card/index.js";

  interface Props {
    id: string;
    title: string;
    logData: string;
  }

  let { id, title, logData }: Props = $props();

  let filterRegex = $state("");

  // Create persistent stores for this panel (id is intentionally captured at init time)
  // svelte-ignore state_referenced_locally
  const fontSizeStore = persistentStore<"xxs" | "xs" | "small" | "normal">(`logPanel-${id}-fontSize`, "normal");
  // svelte-ignore state_referenced_locally
  const wrapTextStore = persistentStore<boolean>(`logPanel-${id}-wrapText`, false);
  // svelte-ignore state_referenced_locally
  const showFilterStore = persistentStore<boolean>(`logPanel-${id}-showFilter`, false);

  let textWrapClass = $derived($wrapTextStore ? "whitespace-pre-wrap" : "whitespace-pre");

  function toggleFontSize(): void {
    fontSizeStore.update((prev) => {
      switch (prev) {
        case "xxs": return "xs";
        case "xs": return "small";
        case "small": return "normal";
        case "normal": return "xxs";
      }
    });
  }

  function toggleWrapText(): void {
    wrapTextStore.update((prev) => !prev);
  }

  function toggleFilter(): void {
    if ($showFilterStore) {
      showFilterStore.set(false);
      filterRegex = "";
    } else {
      showFilterStore.set(true);
    }
  }

  let fontSizeClass = $derived.by(() => {
    switch ($fontSizeStore) {
      case "xxs": return "text-[0.5rem]";
      case "xs": return "text-[0.75rem]";
      case "small": return "text-[0.875rem]";
      case "normal": return "text-base";
    }
  });

  let compiledFilter = $derived.by(() => {
    if (!filterRegex) return null;
    try {
      return new RegExp(filterRegex, "i");
    } catch {
      return null;
    }
  });
  let invalidFilter = $derived(!!filterRegex && !compiledFilter);
  let filteredLogs = $derived(
    compiledFilter ? logData.split("\n").filter((line) => compiledFilter?.test(line)).join("\n") : logData,
  );

  let renderedLogs = $derived(ansiToHtml(filteredLogs, $isDarkMode));

  let preElement = $state<HTMLPreElement>();
  let userScrolledUp = $state(false);

  function handleScroll() {
    if (!preElement) return;
    const { scrollTop, scrollHeight, clientHeight } = preElement;
    userScrolledUp = scrollHeight - scrollTop - clientHeight > 40;
  }

  // Auto scroll to bottom when logs change, unless user has scrolled up
  $effect(() => {
    if (filteredLogs && !userScrolledUp) scrollToLatest();
  });

  function scrollToLatest() {
    if (preElement) preElement.scrollTop = preElement.scrollHeight;
    userScrolledUp = false;
  }
</script>

<Card.Root class="h-full w-full gap-0 overflow-hidden py-0">
  <Card.Header class="border-b px-3 py-2 sm:px-4">
    <h2 class="flex min-w-0 items-center gap-2 self-center pb-0 text-sm font-semibold">
      <Terminal class="size-4 shrink-0 text-chart-2" aria-hidden="true" />
      <span class="truncate">{title}</span>
    </h2>
    <Card.Action>
      <div class="flex items-center gap-1">
        <Button variant="ghost" size="icon-sm" onclick={toggleFontSize} title="Change font size" aria-label="Change font size">
          <Type />
        </Button>
        <Button variant="ghost" size="icon-sm" onclick={toggleWrapText} title="Toggle text wrap" aria-label="Wrap log lines" aria-pressed={$wrapTextStore}>
          <WrapText class={$wrapTextStore ? "text-primary" : ""} />
        </Button>
        <Button variant="ghost" size="icon-sm" onclick={toggleFilter} title="Toggle filter" aria-label="Filter logs" aria-expanded={$showFilterStore}>
          {#if $showFilterStore}<SearchX />{:else}<Search />{/if}
        </Button>
      </div>
    </Card.Action>
    {#if $showFilterStore}
      <div class="col-span-full flex w-full items-center gap-2 pt-2">
        <Input type="text" class="h-8" aria-label="Filter logs by regular expression" aria-invalid={invalidFilter} placeholder="Filter logs (regular expression)" bind:value={filterRegex} />
        <Button variant="ghost" size="icon-sm" onclick={() => (filterRegex = "")} aria-label="Clear filter">
          <CircleX />
        </Button>
      </div>
      {#if invalidFilter}
        <p class="col-span-full text-xs text-destructive" role="status">Enter a valid regular expression to filter the logs.</p>
      {/if}
    {/if}
  </Card.Header>
  <Card.Content class="relative min-h-0 flex-1 bg-muted/35 p-0">
    {#if filteredLogs}
      <!-- svelte-ignore a11y_no_noninteractive_tabindex (The scrolling log needs a keyboard focus target.) -->
      <pre bind:this={preElement} onscroll={handleScroll} tabindex="0" aria-label={title} class="{textWrapClass} {fontSizeClass} h-full overflow-auto p-4 font-mono leading-relaxed">{@html renderedLogs}</pre>
      {#if userScrolledUp}
        <Button variant="outline" size="sm" class="absolute right-4 bottom-3 bg-card" onclick={scrollToLatest}>
          <ArrowDown class="size-3.5" /> Jump to latest
        </Button>
      {/if}
    {:else}
      <p class="p-4 text-sm text-muted-foreground">{compiledFilter ? "No log lines match your filter." : "Waiting for log entries…"}</p>
    {/if}
  </Card.Content>
</Card.Root>
