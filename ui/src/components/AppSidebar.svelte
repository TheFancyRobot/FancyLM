<script lang="ts">
  import type { Component } from "svelte";
  import { link } from "svelte-spa-router";
  import { Activity, AudioLines, Boxes, Cat, ChevronRight, CircleHelp, Cpu, FlaskConical, Gauge, Network, ScrollText, Settings, X } from "@lucide/svelte";
  import * as Sidebar from "$lib/components/ui/sidebar/index.js";
  import * as Collapsible from "$lib/components/ui/collapsible/index.js";
  import { appTitle, defaultAppTitle } from "../stores/theme";
  import { currentRoute } from "../stores/route";
  import { playgroundActivity, docsAgentStreaming } from "../stores/playgroundActivity";
  import { performanceEnabled, models, tailcatStatus, helpAgentEnabled } from "../stores/api";
  import { showUnlistedModels, groupByClass, modelsDashTab } from "../stores/modelDisplay";
  import { modelsMenuOpen, peersMenuOpen, modelsGroupsCollapsed } from "../stores/sidebar";
  import { groupModelsByClass, modelClassLabels, sectionStatusDotColor } from "../lib/modelClasses";
  import type { Model } from "../lib/types";
  import { isComposingKey } from "../lib/ime";
  import { groupModelsByPeer, peerLocalModelID } from "../lib/modelUtils";
  import ConnectionStatus from "./ConnectionStatus.svelte";
  import MiddleTruncate from "./MiddleTruncate.svelte";

  function handleTitleChange(newTitle: string): void {
    const sanitized = newTitle.replace(/\n/g, "").trim().substring(0, 64) || defaultAppTitle;
    appTitle.set(sanitized);
  }

  function handleKeyDown(e: KeyboardEvent): void {
    if (e.key === "Enter" && !isComposingKey(e)) {
      e.preventDefault();
      const target = e.currentTarget as HTMLElement;
      handleTitleChange(target.textContent || "");
      target.blur();
    }
  }

  function handleBlur(e: FocusEvent): void {
    const target = e.currentTarget as HTMLElement;
    handleTitleChange(target.textContent || "");
  }

  // On small viewports the sidebar is an overlay drawer; collapse it when
  // navigation changes the page so the page is not hidden behind it.
  const sidebarCtx = Sidebar.useSidebar();
  let previousRoute = "";
  $effect(() => {
    const route = $currentRoute;
    if (route !== previousRoute) {
      previousRoute = route;
      if (sidebarCtx.isMobile) sidebarCtx.setOpenMobile(false);
    }
  });

  let visibleLocalModels = $derived(
    $models.filter((model) => !model.peerID && ($showUnlistedModels || !model.unlisted)),
  );
  let visiblePeerModels = $derived(
    $models.filter((model) => model.peerID && ($showUnlistedModels || !model.unlisted)),
  );
  // Category groups for the Models sub-menu, non-empty ones only, in
  // MODEL_CLASS_ORDER - the same grouping the Models dashboard uses.
  let peerGroups = $derived(groupModelsByPeer(visiblePeerModels));
  // A peer model's detail page highlights Peers rather than Models.
  let peerModelRoute = $derived.by(() => {
    if (!$currentRoute.startsWith("/models/")) return false;
    let id: string;
    try {
      id = decodeURIComponent($currentRoute.slice("/models/".length));
    } catch {
      return false;
    }
    return $models.some((model) => model.peerID && model.id === id);
  });
  let modelsActive = $derived(
    $currentRoute.startsWith("/models/") ? !peerModelRoute : $currentRoute === "/models" && $modelsDashTab !== "peers",
  );
  let peersActive = $derived(peerModelRoute || ($currentRoute === "/models" && $modelsDashTab === "peers"));
  let localClassGroups = $derived(
    groupModelsByClass(visibleLocalModels).filter((group) => group.models.length > 0),
  );
  // Without categories (the Models page's "Categories" display option), one
  // list in the same order the Models page uses.
  let sortedLocalModels = $derived(
    [...visibleLocalModels].sort((a, b) => a.id.localeCompare(b.id, undefined, { numeric: true })),
  );

  function isGroupCollapsed(classId: string): boolean {
    return $modelsGroupsCollapsed[classId] === true;
  }

  function toggleGroup(classId: string): void {
    modelsGroupsCollapsed.update((groups) => {
      const next = { ...groups };
      if (next[classId]) {
        delete next[classId];
      } else {
        next[classId] = true;
      }
      return next;
    });
  }

  type DotColor = "grey" | "yellow" | "green";
  function statusDotColor(model: Model): DotColor {
    if (model.state === "ready") return "green";
    if (model.state === "starting" || model.state === "stopping") return "yellow";
    return "grey";
  }

  const dotClass: Record<DotColor, string> = {
    grey: "bg-muted-foreground/40",
    yellow: "bg-warning",
    green: "bg-success",
  };
</script>

{#snippet modelMenuItem(model: Model)}
  <Sidebar.MenuSubItem>
    <Sidebar.MenuSubButton
      isActive={$currentRoute === `/models/${encodeURIComponent(model.id)}`}
    >
      {#snippet child({ props })}
        <a href="/models/{encodeURIComponent(model.id)}" use:link {...props} title={model.id} aria-current={$currentRoute === `/models/${encodeURIComponent(model.id)}` ? "page" : undefined}>
          <!-- Peer models have no load state to show, and are listed under their peer. -->
          {#if model.peerID}
            <MiddleTruncate text={peerLocalModelID(model)} class="flex-1" />
          {:else}
            <span class={`size-2 shrink-0 rounded-full ${dotClass[statusDotColor(model)]}`}></span>
            <MiddleTruncate text={model.id} class="flex-1" />
          {/if}
        </a>
      {/snippet}
    </Sidebar.MenuSubButton>
  </Sidebar.MenuSubItem>
{/snippet}

{#snippet categoryGroupItem(classId: string, label: string, groupModels: Model[])}
  {@const open = !isGroupCollapsed(classId)}
  <li>
    <Collapsible.Root open={open} class="gap-0">
      <button
        type="button"
        class="flex h-7 w-full cursor-pointer min-w-0 items-center gap-2 rounded-md px-2 text-xs font-medium text-sidebar-foreground/70 hover:bg-sidebar-accent hover:text-sidebar-accent-foreground"
        onclick={() => toggleGroup(classId)}
        aria-expanded={open}
      >
        <span class="flex size-4 shrink-0 items-center justify-center">
          <span
            class={`size-2 rounded-full ${sectionStatusDotColor(groupModels)}`}
            role="img"
            aria-label={`${groupModels.filter((m) => m.state === "ready").length} of ${groupModels.length} ready`}
          ></span>
        </span>
        <span class="flex-1 truncate text-left">{label}</span>
        <span class="text-sidebar-foreground/50 tabular-nums">{groupModels.length}</span>
        <ChevronRight class={`size-3.5 shrink-0 transition-transform ${open ? "rotate-90" : ""}`} aria-hidden="true" />
      </button>
      <Collapsible.Content>
        <Sidebar.MenuSub class="my-0.5">
          {#each groupModels as model (model.id)}
            {@render modelMenuItem(model)}
          {/each}
        </Sidebar.MenuSub>
      </Collapsible.Content>
    </Collapsible.Root>
  </li>
{/snippet}

<!-- A peer's folding heading row, aligned with the category labels under
     Models so peer IDs do not push their model names further right. -->
{#snippet peerHeading(peerID: string, count: number)}
  {@const key = `peer:${peerID}`}
  {@const open = !isGroupCollapsed(key)}
  <button
    type="button"
    class="flex h-7 w-full cursor-pointer min-w-0 items-center gap-2 rounded-md px-2 text-xs font-medium text-sidebar-foreground/70 hover:bg-sidebar-accent hover:text-sidebar-accent-foreground"
    onclick={() => toggleGroup(key)}
    aria-expanded={open}
    aria-label={`Toggle peer ${peerID}`}
  >
    <span class="size-4 shrink-0"></span>
    <span class="flex-1 truncate text-left">{peerID}</span>
    <span class="text-sidebar-foreground/50 tabular-nums">{count}</span>
    <ChevronRight class={`size-3.5 shrink-0 transition-transform ${open ? "rotate-90" : ""}`} aria-hidden="true" />
  </button>
{/snippet}

{#snippet peersMenuItem()}
  <Sidebar.MenuItem>
    <Collapsible.Root
      open={$peersMenuOpen}
      onOpenChange={(v) => peersMenuOpen.set(v)}
      class="gap-0"
    >
      <Sidebar.MenuButton isActive={peersActive} tooltipContent="Peers">
        {#snippet child({ props })}
          <a href="/models" use:link {...props} aria-current={peersActive && $currentRoute === "/models" ? "page" : undefined} onclick={() => modelsDashTab.set("peers")}>
            <Network />
            <span>Peers</span>
            <span class="ml-auto text-xs tabular-nums text-sidebar-foreground/70">{visiblePeerModels.length}</span>
          </a>
        {/snippet}
      </Sidebar.MenuButton>
      <Sidebar.MenuAction
        type="button"
        aria-label="Toggle peer model list"
        aria-expanded={$peersMenuOpen}
        onclick={() => peersMenuOpen.update((open) => !open)}
      >
        <ChevronRight class={$peersMenuOpen ? "rotate-90" : ""} />
      </Sidebar.MenuAction>
      <Collapsible.Content class="max-h-[min(32dvh,18rem)] overflow-y-auto">
        <ul class="m-0 flex min-w-0 flex-col gap-0.5 p-0">
          {#each peerGroups as group (group.peerID)}
            <li>
              <Collapsible.Root open={!isGroupCollapsed(`peer:${group.peerID}`)} class="gap-0">
                {@render peerHeading(group.peerID, group.models.length)}
                <Collapsible.Content>
                  <Sidebar.MenuSub class="my-0.5">
                    {#each group.models as model (model.id)}
                      {@render modelMenuItem(model)}
                    {/each}
                  </Sidebar.MenuSub>
                </Collapsible.Content>
              </Collapsible.Root>
            </li>
          {/each}
        </ul>
      </Collapsible.Content>
    </Collapsible.Root>
  </Sidebar.MenuItem>
{/snippet}

{#snippet navItem(href: string, label: string, Icon: Component, busy = false)}
  {@const active = $currentRoute === href || (href === "/" && $currentRoute === "/activity")}
  <Sidebar.MenuItem>
    <Sidebar.MenuButton isActive={active} tooltipContent={label}>
      {#snippet child({ props })}
        <a {href} use:link {...props} aria-current={active ? "page" : undefined}>
          <Icon />
          <span class={busy ? "activity-link" : ""}>{label}</span>
        </a>
      {/snippet}
    </Sidebar.MenuButton>
  </Sidebar.MenuItem>
{/snippet}

<Sidebar.Root
  collapsible="icon"
  class="workspace-nav top-[var(--banner-h,0px)] h-[calc(100dvh-var(--banner-h,0px))] [&_[data-slot=sidebar-inner]]:bg-sidebar data-[mobile=true]:bg-sidebar"
>
  <Sidebar.Header class="min-h-16 justify-center border-b px-2 sm:min-h-22">
    <div class="flex min-w-0 items-center gap-3 px-2 group-data-[collapsible=icon]:justify-center group-data-[collapsible=icon]:px-0">
      <span class="workspace-brand grid size-9 shrink-0 place-items-center rounded-[0.7rem]" aria-hidden="true">
        <AudioLines class="size-5" strokeWidth={2.4} />
      </span>
      <div class="min-w-0 group-data-[collapsible=icon]:hidden">
        <span
          contenteditable="plaintext-only"
          aria-label="Workspace name"
          role="textbox"
          tabindex="0"
          class="block truncate rounded-sm text-base font-semibold tracking-tight text-sidebar-foreground outline-none hover:bg-sidebar-accent focus-visible:ring-2 focus-visible:ring-sidebar-ring"
          onblur={handleBlur}
          onkeydown={handleKeyDown}
        >{$appTitle}</span>
        <span class="block truncate text-xs text-muted-foreground">Inference console</span>
      </div>
      {#if sidebarCtx.isMobile}
        <button
          type="button"
          class="ml-auto grid size-9 shrink-0 place-items-center rounded-md text-muted-foreground hover:bg-sidebar-accent focus-visible:ring-2 focus-visible:ring-sidebar-ring"
          aria-label="Close sidebar"
          onclick={() => sidebarCtx.setOpenMobile(false)}
        >
          <X class="size-4" />
        </button>
      {/if}
    </div>
  </Sidebar.Header>

  <Sidebar.Content class="gap-2 pt-2">
    <nav aria-label="Main navigation">
      <Sidebar.Group class="px-3 group-data-[collapsible=icon]:px-2">
        <Sidebar.GroupLabel class="text-muted-foreground">Workspace</Sidebar.GroupLabel>
        <Sidebar.GroupContent>
          <Sidebar.Menu class="gap-1">
            {@render navItem("/", "Activity", Activity)}
            <Sidebar.MenuItem>
              <Collapsible.Root open={$modelsMenuOpen} class="gap-0">
                <Sidebar.MenuButton isActive={modelsActive} tooltipContent="Models">
                  {#snippet child({ props })}
                    <a href="/models" use:link {...props} aria-current={modelsActive && $currentRoute === "/models" ? "page" : undefined} onclick={() => modelsDashTab.set("local")}>
                      <Boxes />
                      <span>Models</span>
                    </a>
                  {/snippet}
                </Sidebar.MenuButton>
                <Sidebar.MenuAction
                  type="button"
                  aria-label="Toggle local model list"
                  aria-expanded={$modelsMenuOpen}
                  onclick={() => modelsMenuOpen.update((open) => !open)}
                >
                  <ChevronRight class={$modelsMenuOpen ? "rotate-90" : ""} />
                </Sidebar.MenuAction>
                <Collapsible.Content class="max-h-[min(32dvh,18rem)] overflow-y-auto">
                  {#if $groupByClass}
                    <ul class="m-0 flex min-w-0 flex-col gap-0.5 p-0">
                      {#each localClassGroups as group (group.class)}
                        {@render categoryGroupItem(group.class, modelClassLabels[group.class], group.models)}
                      {/each}
                    </ul>
                  {:else if sortedLocalModels.length > 0}
                    <Sidebar.MenuSub class="my-0.5">
                      {#each sortedLocalModels as model (model.id)}
                        {@render modelMenuItem(model)}
                      {/each}
                    </Sidebar.MenuSub>
                  {/if}
                </Collapsible.Content>
              </Collapsible.Root>
            </Sidebar.MenuItem>
            {#if peerGroups.length > 0}
              {@render peersMenuItem()}
            {/if}
            {@render navItem("/playground", "Playground", FlaskConical, $playgroundActivity)}
          </Sidebar.Menu>
        </Sidebar.GroupContent>
      </Sidebar.Group>

      <Sidebar.Group class="px-3 group-data-[collapsible=icon]:px-2">
        <Sidebar.GroupLabel class="text-muted-foreground">Infrastructure</Sidebar.GroupLabel>
        <Sidebar.GroupContent>
          <Sidebar.Menu class="gap-1">
            {#if $performanceEnabled}
              {@render navItem("/performance", "Performance", Gauge)}
            {/if}
            {@render navItem("/hardware", "Hardware", Cpu)}
            {@render navItem("/logs", "Logs", ScrollText)}
            {#if $tailcatStatus.enabled}
              {@render navItem("/tailcat", "Tailcat", Cat)}
            {/if}
          </Sidebar.Menu>
        </Sidebar.GroupContent>
      </Sidebar.Group>
    </nav>
  </Sidebar.Content>

  <Sidebar.Footer class="gap-3 border-t px-3 py-3 group-data-[collapsible=icon]:px-2">
    <Sidebar.Menu class="gap-1">
      {#if $helpAgentEnabled}
        {@render navItem("/help", "Help", CircleHelp, $docsAgentStreaming)}
      {/if}
      {@render navItem("/settings", "Settings", Settings)}
    </Sidebar.Menu>
    <ConnectionStatus />
  </Sidebar.Footer>
  <Sidebar.Rail />
</Sidebar.Root>
