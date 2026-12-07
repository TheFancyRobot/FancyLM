<script lang="ts">
  import { onMount } from "svelte";
  import { link } from "svelte-spa-router";
  import {
    activeProfile,
    fetchPlaygroundModels,
    inferencePaused,
    models,
    pauseInference,
    profiles,
    resumeInference,
    selectorModels,
    unloadAllModels,
    fetchPeers,
    refreshPeer,
    setActiveProfile,
    pendingProfileSwitch,
  } from "../stores/api";
  import { loadingMessage, loadingPercent, statusDotColor } from "../stores/modelLoad";
  import {
    showUnlistedModels as showUnlisted,
    showCapabilityTags,
    groupByClass,
    collapsedSections,
    modelsDashTab,
    type ModelsDashTab,
  } from "../stores/modelDisplay";
  import { listCapabilityBadges, capabilityBadgeClass } from "../lib/capabilities";
  import { groupModelsByClass, modelClassLabels, sectionStatusDotColor } from "../lib/modelClasses";
  import type { Model, PeerStatus, Profile } from "../lib/types";
  import ModelLoadButton from "../components/ModelLoadButton.svelte";
  import Tag from "../components/Tag.svelte";
  import * as Card from "$lib/components/ui/card/index.js";
  import * as Collapsible from "$lib/components/ui/collapsible/index.js";
  import { Button } from "$lib/components/ui/button/index.js";
  import { Input } from "$lib/components/ui/input/index.js";
  import * as DropdownMenu from "$lib/components/ui/dropdown-menu/index.js";
  import { Tabs, TabsList, TabsTrigger, TabsContent } from "$lib/components/ui/tabs/index.js";
  import { PowerOff, Loader2, ExternalLink, Pause, Play, ChevronDown, ChevronRight, SlidersHorizontal, RefreshCw, Search, X } from "@lucide/svelte";
  import { modelServerPath, groupModelsByPeer, peerLocalModelID } from "../lib/modelUtils";
  import { formatUptime } from "../lib/format";
  import { screenWidth } from "../stores/theme";

  import { apiUrl } from "../lib/apiPath";
  import { gib, type Placement } from "../lib/placement";
  import ModelSettings from "../components/ModelSettings.svelte";
  import ModelDirectories from "../components/ModelDirectories.svelte";

  let placement = $state<Placement>();
  let disconnected = $state(false);
  let gpuMemoryOpen = $state<boolean>();
  async function refreshPlacement() {
    try {
      const response = await fetch(apiUrl("/api/placement"));
      if (response.ok) placement = await response.json();
    } catch { disconnected = true; }
  }
  onMount(() => {
    const stream = new EventSource(apiUrl("/api/placement/events"));
    stream.onmessage = event => {
      placement = JSON.parse(event.data);
      disconnected = false;
    };
    stream.onerror = () => { disconnected = true; };
    return () => stream.close();
  });

  let unloadingAll = $state(false);
  let togglingPause = $state(false);

  // Catalog status per peer, from /api/peers. Only peers with model rules
  // have a catalog, and only those can be refreshed.
  let peerStatus = $state<Record<string, PeerStatus>>({});
  let refreshingPeers = $state<Record<string, boolean>>({});
  let peerRefreshErrors = $state<Record<string, string>>({});

  // A fresh status replaces any manual refresh error: its lastError is the
  // current word on the catalog, failure or recovery.
  async function loadPeerStatus(): Promise<void> {
    try {
      const peers = await fetchPeers();
      peerStatus = Object.fromEntries(peers.map((p) => [p.id, p]));
      peerRefreshErrors = {};
    } catch (e) {
      console.error(e);
    }
  }

  async function handleRefreshPeer(peerID: string): Promise<void> {
    refreshingPeers = { ...refreshingPeers, [peerID]: true };
    const { [peerID]: _, ...otherErrors } = peerRefreshErrors;
    peerRefreshErrors = otherErrors;
    try {
      const status = await refreshPeer(peerID);
      peerStatus = { ...peerStatus, [peerID]: status };
    } catch (e) {
      await loadPeerStatus();
      peerRefreshErrors = { ...peerRefreshErrors, [peerID]: e instanceof Error ? e.message : String(e) };
    } finally {
      const { [peerID]: _, ...rest } = refreshingPeers;
      refreshingPeers = rest;
    }
  }

  function peerRefreshTitle(peerID: string): string {
    const catalog = peerStatus[peerID]?.catalog;
    if (!catalog) return "No model rules; this peer's models are listed in the config";
    const parts = ["Refresh models from this peer"];
    if (catalog.fetchedAt) parts.push(`Last fetched ${new Date(catalog.fetchedAt).toLocaleString()}`);
    if (catalog.lastError) parts.push(`Last error: ${catalog.lastError}`);
    return parts.join("\n");
  }

  // Scheduled catalog fetches run in the background and only announce model
  // list changes, so poll the status to show their errors and recoveries.
  const PEER_STATUS_POLL_MS = 10_000;

  onMount(() => {
    void fetchPlaygroundModels();
    void loadPeerStatus();
    const timer = setInterval(() => {
      if (document.visibilityState === "visible") void loadPeerStatus();
    }, PEER_STATUS_POLL_MS);
    return () => clearInterval(timer);
  });

  let visibleModels = $derived(
    $showUnlisted ? $models : $models.filter((m) => !m.unlisted)
  );
  let localModels = $derived(visibleModels.filter((model) => !model.peerID));
  let query = $state("");
  let normalizedQuery = $derived(query.trim().toLowerCase());

  function matchesQuery(model: Model): boolean {
    return [model.id, model.name, ...(model.aliases ?? [])].some(
      (value) => value?.toLowerCase().includes(normalizedQuery),
    );
  }

  let matchingLocalModels = $derived(localModels.filter(matchesQuery));
  // Sections in MODEL_CLASS_ORDER with only the non-empty ones rendered, so a
  // fleet without video models never sees an empty Video card.
  let localClassGroups = $derived(
    groupModelsByClass(matchingLocalModels).filter((group) => group.models.length > 0)
  );
  // Unified view: one list, same locale-aware order the sections use, so
  // switching modes does not reshuffle models that stay visible.
  let sortedLocalModels = $derived(
    [...matchingLocalModels].sort((a, b) => a.id.localeCompare(b.id, undefined, { numeric: true }))
  );
  let peerModels = $derived(visibleModels.filter((model) => model.peerID));
  // One section per configured peer from /api/peers, so a peer without
  // models (a failed first fetch, an empty catalog) keeps its error and
  // refresh button. Peers only known from the model list are kept too.
  let peerGroups = $derived.by(() => {
    const groups = groupModelsByPeer(peerModels);
    const known = new Set(groups.map((g) => g.peerID));
    for (const peerID of Object.keys(peerStatus)) {
      if (!known.has(peerID)) groups.push({ peerID, models: [] });
    }
    return groups.sort((a, b) => a.peerID.localeCompare(b.peerID, undefined, { numeric: true }));
  });
  let matchingPeerGroups = $derived(
    normalizedQuery
      ? peerGroups
          .map((group) => ({
            ...group,
            models: group.peerID.toLowerCase().includes(normalizedQuery) ? group.models : group.models.filter(matchesQuery),
          }))
          .filter((group) => group.models.length > 0 || group.peerID.toLowerCase().includes(normalizedQuery))
      : peerGroups,
  );

  // Tabs with nothing to show are hidden; Local stays as the empty state when
  // every tab is empty. A stored tab that is hidden (no profiles configured
  // any more, peers not loaded yet) falls back to the first tab without
  // overwriting the stored choice, so it comes back once it has content again.
  let tabs = $derived.by(() => {
    const list: { id: ModelsDashTab; label: string; count: number }[] = [];
    if (localModels.length > 0) list.push({ id: "local", label: "Local", count: localModels.length });
    if (peerGroups.length > 0) list.push({ id: "peers", label: "Peers", count: peerModels.length });
    if ($selectorModels.length > 0) list.push({ id: "selectors", label: "Selectors", count: $selectorModels.length });
    if ($profiles.length > 0) list.push({ id: "profiles", label: "Profiles", count: $profiles.length });
    if (list.length === 0) list.push({ id: "local", label: "Local", count: 0 });
    return list;
  });
  let currentTab = $derived<ModelsDashTab>(
    tabs.some((tab) => tab.id === $modelsDashTab) ? $modelsDashTab : tabs[0].id
  );

  function profileMappings(profile: Profile): [string, string][] {
    return Object.entries(profile.pins ?? {}).sort(([a], [b]) =>
      a.localeCompare(b, undefined, { numeric: true })
    );
  }

  function findModel(id: string): Model | undefined {
    return $models.find((m) => m.id === id) ?? $models.find((m) => m.aliases?.includes(id));
  }

  let profileError = $state("");

  async function handleSetProfile(id: string | null): Promise<void> {
    profileError = "";
    try {
      await setActiveProfile(id);
    } catch (e) {
      profileError = e instanceof Error ? e.message : String(e);
    }
  }

  let readyCount = $derived($models.filter((m) => m.state === "ready").length);
  let anyReady = $derived(readyCount > 0);

  async function handleUnloadAll(): Promise<void> {
    unloadingAll = true;
    try {
      await unloadAllModels();
    } catch (e) {
      console.error(e);
    } finally {
      unloadingAll = false;
    }
  }

  function isSectionCollapsed(sectionId: string): boolean {
    return $collapsedSections[sectionId] === true;
  }

  function toggleSection(sectionId: string): void {
    collapsedSections.update((sections) => {
      const next = { ...sections };
      if (next[sectionId]) {
        delete next[sectionId];
      } else {
        next[sectionId] = true;
      }
      return next;
    });
  }

  async function handleTogglePause(): Promise<void> {
    togglingPause = true;
    try {
      if ($inferencePaused) {
        await resumeInference();
      } else {
        await pauseInference();
      }
    } catch (e) {
      console.error(e);
    } finally {
      togglingPause = false;
    }
  }
</script>

{#snippet modelRow(model: Model)}
  {@const percent = loadingPercent(model)}
  {@const message = loadingMessage(model)}
  {@const displayName = model.name || (model.peerID ? peerLocalModelID(model) : model.id)}
  {@const runtime = model.peerID ? undefined : placement?.models[model.id]}
  {@const badges = $showCapabilityTags ? listCapabilityBadges(model) : []}
  <li class="relative grid min-w-0 gap-3 px-4 py-4 hover:bg-muted/35 sm:px-5 sm:py-5 md:grid-cols-[minmax(0,1fr)_auto] md:items-center md:gap-6">
    <div class="min-w-0 space-y-2">
      <div class="space-y-1">
        <a
          href="/models/{encodeURIComponent(model.id)}"
          use:link
          class="block w-fit max-w-full rounded-sm text-[0.975rem] leading-snug font-semibold wrap-anywhere hover:text-primary hover:underline focus-visible:ring-2 focus-visible:ring-ring"
        >{displayName}</a>
        {#if displayName !== model.id}
          <p class="text-sm leading-relaxed wrap-anywhere text-muted-foreground">{model.id}</p>
        {/if}
        {#if model.aliases?.length}
          <p class="text-sm leading-relaxed wrap-anywhere text-muted-foreground">Aliases: {model.aliases.join(", ")}</p>
        {/if}
      </div>
      {#if runtime || badges.length > 0 || model.unlisted}
        <div class="flex flex-wrap items-center gap-x-4 gap-y-2 text-sm leading-snug text-muted-foreground">
          {#if runtime?.engine}<span>{runtime.engine}</span>{/if}
          {#if runtime && runtime.seconds > 0}
            <span title={`${runtime.seconds} seconds (${runtime.source})`}>
              Idle timeout <span class="font-medium text-foreground">{formatUptime(runtime.seconds * 1000)}</span>
            </span>
          {/if}
          {#each Object.entries(runtime?.cards ?? {}) as [id, mib] (id)}
            <span title={id}>GPU {placement?.cards.find((card) => card.id === id)?.index ?? id} · {gib(mib)} GiB est.</span>
          {/each}
          {#if runtime?.waiting}
            <span class="text-[var(--warning-text)]" role="status">{runtime.waiting}</span>
          {:else if runtime && runtime.active > 0}
            <span>{runtime.active} active {runtime.active === 1 ? "request" : "requests"}</span>
          {:else if runtime?.expiresAt && placement}
            <span>Unloads in {formatUptime(Date.parse(runtime.expiresAt) - Date.parse(placement.time))}</span>
          {/if}
          {#if badges.length > 0 || model.unlisted}
            <div class="flex flex-wrap items-center gap-1.5">
              {#each badges as badge (badge.key)}
                <Tag class={capabilityBadgeClass[badge.key] ?? ""}>{badge.label}</Tag>
              {/each}
              {#if model.unlisted}<Tag>Unlisted</Tag>{/if}
            </div>
          {/if}
        </div>
      {/if}
      {#if message}
        <p class="text-sm leading-relaxed wrap-anywhere text-muted-foreground">{message}</p>
      {/if}
    </div>

    <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-2 md:justify-end">
      <span class={[
        "inline-flex min-h-7 shrink-0 items-center gap-1.5 rounded-md px-2.5 text-xs font-medium capitalize tabular-nums",
        model.state === "ready" ? "bg-success/12 text-success" : "bg-muted text-muted-foreground",
      ]}>
        {#if !model.peerID}
          <span class={["size-1.5 rounded-full", statusDotColor(model)]} aria-hidden="true"></span>
        {/if}
        {model.state}{#if percent !== undefined} · {percent}%{/if}
      </span>
      {#if !model.peerID}
        <div class="flex shrink-0 items-center gap-1">
          {#if runtime}
            <ModelSettings id={model.id} {runtime} onSaved={() => { void refreshPlacement(); void fetchPlaygroundModels(); }} />
          {/if}
          <a
            href={modelServerPath(model.id)}
            target="_blank"
            rel="noopener noreferrer"
            class="grid size-9 place-items-center rounded-md text-muted-foreground hover:bg-accent hover:text-accent-foreground focus-visible:ring-2 focus-visible:ring-ring"
            title="Open model server"
            aria-label="Open model server"
          >
            <ExternalLink class="size-4" />
          </a>
          <ModelLoadButton {model} />
        </div>
      {/if}
    </div>

    {#if percent !== undefined}
      <div aria-hidden="true" class="absolute inset-x-0 bottom-0 h-0.5 bg-muted">
        <div class="h-full bg-warning transition-[width] duration-500 motion-reduce:transition-none" style:width="{percent}%"></div>
      </div>
    {/if}
  </li>
{/snippet}

{#snippet modelSection(sectionId: string, title: string, sectionModels: Model[])}
  {@const collapsed = !normalizedQuery && isSectionCollapsed(sectionId)}
  {@const readyCount = sectionModels.filter((m) => m.state === "ready").length}
  <Card.Root class="shrink-0 gap-0 overflow-hidden py-0">
    <h2 class="p-0">
      <button
        type="button"
        class={["flex min-h-13 w-full items-center gap-2 px-4 py-3 text-left hover:bg-muted/50 focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring sm:px-5", !collapsed && "border-b"]}
        disabled={!!normalizedQuery}
        onclick={() => toggleSection(sectionId)}
        aria-expanded={!collapsed}
      >
        <span
          class={["size-2.5 shrink-0 rounded-full", sectionStatusDotColor(sectionModels)]}
          role="img"
          aria-label={`${readyCount} of ${sectionModels.length} ready`}
        ></span>
        <span class="text-base font-semibold">{title}</span>
        <span class="rounded-md bg-muted px-1.5 py-0.5 text-xs font-medium text-muted-foreground tabular-nums">{sectionModels.length}</span>
        <ChevronDown
          class={["ml-auto size-4 shrink-0 text-muted-foreground transition-transform motion-reduce:transition-none", collapsed && "-rotate-90"]}
          aria-hidden="true"
        />
      </button>
    </h2>
    {#if !collapsed}
      {#if sectionModels.length === 0}
        <p class="px-4 py-9 text-center text-sm text-muted-foreground">No {title.toLowerCase()} available</p>
      {:else}
        <ul class="divide-y" role="list">
          {#each sectionModels as model (model.id)}
            {@render modelRow(model)}
          {/each}
        </ul>
      {/if}
    {/if}
  </Card.Root>
{/snippet}

{#snippet peerSection()}
  <Card.Root class="shrink-0 gap-0 overflow-hidden py-0">
    <Card.Content class="p-0">
    {#if matchingPeerGroups.length === 0}
      <div class="text-muted-foreground px-3 py-6 sm:px-4 text-center text-sm">
        {normalizedQuery ? "No peer models match your search." : "No peer models available."}
      </div>
    {:else}
      <div class="divide-y">
        {#each matchingPeerGroups as group (group.peerID)}
          {@const key = `peer:${group.peerID}`}
          {@const peerCollapsed = !normalizedQuery && isSectionCollapsed(key)}
          {@const refreshing = refreshingPeers[group.peerID] === true}
          {@const refreshError = peerRefreshErrors[group.peerID] ?? peerStatus[group.peerID]?.catalog?.lastError}
          <div>
            <div class="flex min-h-13 items-center gap-3 bg-muted/30 px-4 py-2.5 sm:px-5">
              <button
                type="button"
                class="flex min-w-0 flex-1 cursor-pointer items-center gap-2"
                disabled={!!normalizedQuery}
                onclick={() => toggleSection(key)}
                aria-expanded={!peerCollapsed}
              >
                <ChevronRight
                  class={`text-muted-foreground size-4 shrink-0 transition-transform ${peerCollapsed ? "" : "rotate-90"}`}
                  aria-hidden="true"
                />
                <span class="truncate text-sm font-medium">{group.peerID}</span>
                <span class="text-muted-foreground text-xs">{group.models.length}</span>
                {#if refreshError}
                  <span class="text-destructive min-w-0 truncate text-xs" title={refreshError}>{refreshError}</span>
                {/if}
              </button>
              <Button
                variant="ghost"
                size="icon"
                class="size-7 shrink-0"
                onclick={() => handleRefreshPeer(group.peerID)}
                disabled={refreshing || !peerStatus[group.peerID]?.catalog}
                title={peerRefreshTitle(group.peerID)}
                aria-label={`Refresh models from ${group.peerID}`}
              >
                <RefreshCw class={`size-3.5 ${refreshing ? "animate-spin" : ""}`} />
              </Button>
            </div>
            {#if !peerCollapsed}
              {#if group.models.length > 0}
                <ul class="divide-y border-t" role="list">
                  {#each group.models as model (model.id)}
                    {@render modelRow(model)}
                  {/each}
                </ul>
              {:else}
                <p class="border-t px-4 py-5 text-sm text-muted-foreground sm:px-5">No models from this peer</p>
              {/if}
            {/if}
          </div>
        {/each}
      </div>
    {/if}
    </Card.Content>
  </Card.Root>
{/snippet}

{#snippet selectorSection()}
  <Card.Root class="shrink-0 gap-0 overflow-hidden py-0">
    <Card.Content class="p-0">
      <div class="divide-y">
        {#each $selectorModels as selector (selector.id)}
          <div class="hover:bg-muted/50 flex items-center gap-3 px-3 py-2.5 sm:px-4">
            <div class="min-w-0 flex-1">
              <div class="truncate text-sm font-medium">
                {selector.name ? `${selector.id} - ${selector.name}` : selector.id}
              </div>
              {#if selector.description}
                <div class="text-muted-foreground truncate text-xs">
                  {selector.description}
                </div>
              {/if}
              <div class="text-muted-foreground flex flex-wrap items-center gap-x-1 text-xs">
                <span>targets:</span>
                {#each selector.targets ?? [] as target, i (target)}
                  {#if i > 0}<span>,</span>{/if}
                  <a
                    href="/models/{encodeURIComponent(target)}"
                    use:link
                    class="hover:text-foreground hover:underline"
                  >{target}</a>
                {/each}
              </div>
            </div>
            {#if selector.strategy === "spillover" && selector.spillover}
              <Tag>spillover {selector.spillover}</Tag>
            {/if}
            {#if selector.strategy === "fit" && selector.noEvict}
              <Tag>no evict</Tag>
            {/if}
            <Tag class="px-1.5 text-[0.625rem] uppercase">{selector.strategy}</Tag>
          </div>
        {/each}
      </div>
    </Card.Content>
  </Card.Root>
{/snippet}

{#snippet profilesSection()}
  {#if profileError}
    <div class="text-destructive text-sm" role="alert">{profileError}</div>
  {/if}
  {#if !$activeProfile}
    <div class="text-muted-foreground text-sm">No profile is active. Activate one to pin its models.</div>
  {/if}
  {#each $profiles as profile (profile.id)}
    {@const active = profile.id === $activeProfile}
    {@const mappings = profileMappings(profile)}
    <Card.Root class={`shrink-0 gap-0 overflow-hidden py-0 ${active ? "ring-success/60 ring-2" : ""}`}>
      <Card.Header class="shrink-0 border-b px-3 py-2.5 sm:px-4">
        <div class="flex items-center gap-2">
          <div class="flex min-w-0 flex-1 flex-col gap-0.5">
            <span class="flex min-w-0 items-center gap-2">
              <Card.Title class="truncate text-sm">{profile.id}</Card.Title>
              {#if active}
                <Tag class="bg-success/15 text-success">Active</Tag>
              {/if}
              <span class="text-muted-foreground text-xs">
                {mappings.length} {mappings.length === 1 ? "mapping" : "mappings"}
              </span>
            </span>
            {#if profile.description}
              <span class="text-muted-foreground text-xs">{profile.description}</span>
            {/if}
          </div>
          <Button
            variant={active ? "ghost" : "outline"}
            size="sm"
            class="shrink-0"
            disabled={$pendingProfileSwitch !== undefined}
            onclick={() => handleSetProfile(active ? null : profile.id)}
            title={active ? "Deactivate this profile" : "Make this the active profile"}
          >
            {#if $pendingProfileSwitch !== undefined && ($pendingProfileSwitch === profile.id || (active && $pendingProfileSwitch === null))}
              <Loader2 class="size-3.5 animate-spin" />
            {/if}
            {active ? "Deactivate" : "Activate"}
          </Button>
        </div>
      </Card.Header>
      <Card.Content class="p-0">
        {#if mappings.length === 0}
          <div class="text-muted-foreground px-3 py-4 text-center text-sm sm:px-4">No mappings</div>
        {:else}
          <div class="divide-y">
            {#each mappings as [modelID, target] (modelID)}
              {@const targetModel = target ? findModel(target) : undefined}
              <div class="hover:bg-muted/50 flex items-center gap-3 px-3 py-2.5 sm:px-4 has-[>button]:py-1.5">
                {#if targetModel && !targetModel.peerID}
                  <span class={`size-2.5 shrink-0 rounded-full ${statusDotColor(targetModel)}`} role="img" aria-label={`Model ${targetModel.state}`}></span>
                {/if}
                <span class="max-w-[45%] truncate text-sm font-medium">{modelID}</span>
                <span class="text-muted-foreground text-xs" aria-hidden="true">→</span>
                {#if target}
                  {#if targetModel}
                    <a
                      href="/models/{encodeURIComponent(targetModel.id)}"
                      use:link
                      class="min-w-0 flex-1 truncate text-sm hover:text-foreground hover:underline"
                    >{target}</a>
                    {#if active && !targetModel.peerID}
                      <ModelLoadButton model={targetModel} />
                    {/if}
                  {:else}
                    <span class="min-w-0 truncate text-sm">{target}</span>
                  {/if}
                {:else}
                  <Tag class="px-1.5 text-[0.625rem] uppercase">disabled</Tag>
                {/if}
              </div>
            {/each}
          </div>
        {/if}
      </Card.Content>
    </Card.Root>
  {/each}
{/snippet}

{#snippet displayOptions()}
  <DropdownMenu.Root>
    <DropdownMenu.Trigger
      class="text-muted-foreground hover:bg-muted hover:text-foreground inline-flex size-7 items-center justify-center rounded-lg"
      title="Display options"
      aria-label="Display options"
    >
      <SlidersHorizontal class="size-4" />
    </DropdownMenu.Trigger>
    <DropdownMenu.Content align="end" class="min-w-[14rem]">
      <DropdownMenu.Label class="text-xs font-medium uppercase tracking-wider">
        Display Options
      </DropdownMenu.Label>
      <DropdownMenu.CheckboxItem
        checked={$groupByClass}
        onCheckedChange={(v) => groupByClass.set(!!v)}
        closeOnSelect={false}
      >
        <span class="flex-1">Categories</span>
      </DropdownMenu.CheckboxItem>
      <DropdownMenu.CheckboxItem
        checked={$showUnlisted}
        onCheckedChange={(v) => showUnlisted.set(!!v)}
        closeOnSelect={false}
      >
        <span class="flex-1">Show unlisted models</span>
        <span class="text-muted-foreground text-xs">
          ({$models.filter((m) => m.unlisted).length})
        </span>
      </DropdownMenu.CheckboxItem>
    </DropdownMenu.Content>
  </DropdownMenu.Root>
{/snippet}

<div class="flex min-h-full flex-col gap-4 pb-5">
  <Card.Root class="shrink-0 gap-0 overflow-hidden py-0">
    <Card.Header class="shrink-0 gap-2 px-3 py-3 sm:px-4">
      <div class="flex flex-col gap-2 sm:flex-row sm:flex-wrap sm:items-center">
        <div class="flex min-w-0 flex-wrap items-center gap-2">
          <span class={["inline-flex items-center gap-1.5 rounded-md px-2 py-1 text-xs font-semibold", readyCount > 0 ? "bg-success/12 text-success" : "bg-muted text-muted-foreground"]}>
            <span class="size-1.5 rounded-full bg-current" aria-hidden="true"></span>
            {readyCount} ready
          </span>
          <span class="text-sm text-muted-foreground">{visibleModels.length} of {$models.length} models shown</span>
        </div>
        <div class="flex items-center gap-2 sm:ml-auto">
          <Button
            variant="outline"
            size="sm"
            class="flex-1 sm:flex-none"
            onclick={handleTogglePause}
            disabled={togglingPause}
            title={$inferencePaused
              ? "Accept inference requests again"
              : "Unload all models and reject inference requests until resumed"}
          >
            {#if togglingPause}
              <Loader2 class="size-3.5 animate-spin" />
            {:else if $inferencePaused}
              <Play class="size-3.5" />
            {:else}
              <Pause class="size-3.5" />
            {/if}
            {$inferencePaused ? "Resume inference" : "Pause inference"}
          </Button>
          <Button
            variant="outline"
            size="sm"
            class="flex-1 sm:flex-none"
            onclick={handleUnloadAll}
            disabled={!anyReady || unloadingAll}
          >
            {#if unloadingAll}
              <Loader2 class="size-3.5 animate-spin" />
            {:else}
              <PowerOff class="size-3.5" />
            {/if}
            Unload all
          </Button>
          {@render displayOptions()}
        </div>
      </div>
    </Card.Header>
    <ModelDirectories />
  </Card.Root>

  <Tabs value={currentTab} onValueChange={(v) => v && modelsDashTab.set(v as ModelsDashTab)} class="gap-3">
    <TabsList
      variant="line"
      class="workspace-tablist w-full max-w-full justify-start overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
    >
      {#each tabs as tab (tab.id)}
        <TabsTrigger value={tab.id} class="flex-none px-2">
          {tab.label}
          <span class="text-muted-foreground text-xs tabular-nums">{tab.count}</span>
        </TabsTrigger>
      {/each}
    </TabsList>

    {#if currentTab === "local" || currentTab === "peers"}
      <div class="relative w-full max-w-sm">
        <Search class="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
        <Input type="search" aria-label="Search models" placeholder="Search models by name or ID" class="h-10 bg-card pr-10 pl-9 [&::-webkit-search-cancel-button]:hidden" bind:value={query} />
        {#if query}
          <Button variant="ghost" size="icon-sm" aria-label="Clear model search" class="absolute top-1/2 right-1.5 -translate-y-1/2" onclick={() => (query = "")}>
            <X class="size-4" />
          </Button>
        {/if}
      </div>
    {/if}

    <TabsContent value="local" class="mt-2 flex flex-col gap-5 sm:gap-6">
      {#if disconnected}<p role="status" class="text-muted-foreground text-sm">GPU status disconnected. Reconnecting…</p>{/if}
      {#if placement && (placement.cards.length > 0 || Object.values(placement.models).some(m => m.engine))}
        <Card.Root class="gap-0 p-0">
          <Collapsible.Root open={gpuMemoryOpen ?? $screenWidth !== "xs"} onOpenChange={(open) => gpuMemoryOpen = open}>
            <h2 class="p-0">
              <Collapsible.Trigger class="group flex min-h-13 w-full items-center gap-2 px-4 py-3 text-left text-base font-semibold hover:bg-muted/50 focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring sm:px-5">
                {placement.simulated ? "Simulated GPU memory" : "GPU memory"}
                {#if placement.cards.length}
                  <span class="rounded-md bg-muted px-1.5 py-0.5 text-xs font-medium text-muted-foreground tabular-nums">{placement.cards.length}</span>
                {/if}
                <ChevronDown class="ml-auto size-4 shrink-0 text-muted-foreground transition-transform group-data-[state=open]:rotate-180 motion-reduce:transition-none" aria-hidden="true" />
              </Collapsible.Trigger>
            </h2>
            <Collapsible.Content>
              <ul class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,9rem),1fr))] gap-3 px-4 pt-1 pb-4 sm:grid-cols-[repeat(auto-fit,minmax(min(100%,14rem),1fr))] sm:px-5 sm:pb-5" role="list">
                {#each [...placement.cards].sort((a, b) => a.index - b.index) as card (card.id)}
                  {@const used = Math.max(0, Math.min(card.totalMiB - card.freeMiB, card.totalMiB))}
                  <li class="min-w-0 space-y-3 rounded-lg border bg-muted/35 p-3 sm:p-4">
                    <div class="min-w-0 space-y-0.5">
                      <h3 class="pb-0 text-sm leading-tight font-semibold">GPU {card.index}</h3>
                      <p class="text-sm leading-snug wrap-anywhere text-muted-foreground">{card.name}</p>
                    </div>
                    {#if card.stale || card.totalMiB <= 0}
                      <p class="py-2 text-sm text-muted-foreground">Reading unavailable</p>
                    {:else}
                      <div class="space-y-2">
                        <p class="flex flex-wrap items-baseline gap-x-1.5 gap-y-0.5 text-xs text-muted-foreground">
                          <span class="text-xl leading-none font-semibold tracking-tight text-foreground tabular-nums">{gib(card.freeMiB)} GiB</span>
                          <span>free of {gib(card.totalMiB)} GiB</span>
                        </p>
                        <div class="h-1.5 overflow-hidden rounded-full bg-muted" aria-hidden="true">
                          <div class="h-full rounded-full bg-chart-2" style:width={(100 * (1 - used / card.totalMiB)) + "%"}></div>
                        </div>
                      </div>
                    {/if}
                    <p class="font-mono text-xs wrap-anywhere text-muted-foreground">{card.id}</p>
                  </li>
                {:else}
                  <li class="text-sm text-muted-foreground">Waiting for GPU readings</li>
                {/each}
              </ul>
            </Collapsible.Content>
          </Collapsible.Root>
        </Card.Root>
      {/if}
      {#if normalizedQuery && matchingLocalModels.length === 0}
        <p class="workspace-panel p-6 text-sm text-muted-foreground" role="status">No local models match your search.</p>
      {:else if $groupByClass}
        {#if localClassGroups.length === 0}
          {@render modelSection("local", "Local models", matchingLocalModels)}
        {:else}
          {#each localClassGroups as group (group.class)}
            {@render modelSection(
              group.class,
              modelClassLabels[group.class],
              group.models
            )}
          {/each}
        {/if}
      {:else}
        {@render modelSection("local", "Local models", sortedLocalModels)}
      {/if}
    </TabsContent>

    <TabsContent value="peers" class="mt-2">
      {@render peerSection()}
    </TabsContent>

    <TabsContent value="selectors" class="mt-2">
      {@render selectorSection()}
    </TabsContent>

    <TabsContent value="profiles" class="mt-2 flex flex-col gap-3 sm:gap-4">
      {@render profilesSection()}
    </TabsContent>
  </Tabs>
</div>
