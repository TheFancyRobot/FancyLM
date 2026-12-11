<script lang="ts">
  import { onMount } from "svelte";
  import type { Component, ComponentType, SvelteComponent } from "svelte";
  import Router, { replace } from "svelte-spa-router";
  import { wrap } from "svelte-spa-router/wrap";
  import AppSidebar from "./components/AppSidebar.svelte";
  import RouteLoadingImpl from "./components/RouteLoading.svelte";
  import AlwaysMountedStub from "./routes/AlwaysMountedStub.svelte";
  import * as Sidebar from "$lib/components/ui/sidebar/index.js";
  import * as Tooltip from "$lib/components/ui/tooltip/index.js";
  import * as Select from "$lib/components/ui/select/index.js";
  import * as DropdownMenu from "$lib/components/ui/dropdown-menu/index.js";
  import { Check, ChevronDown, FlaskConical, Loader2, Monitor, Moon, Pause, Play, Sun } from "@lucide/svelte";
  import {
    activeProfile,
    checkPerformanceEnabled,
    enableAPIEvents,
    helpAgentEnabled,
    inferencePaused,
    profiles,
    resumeInference,
    setActiveProfile,
    pendingProfileSwitch,
  } from "./stores/api";
  import { initScreenWidth, initSystemThemeListener, isDarkMode, themeMode, themeName, appTitle, connectionState, type ThemeMode } from "./stores/theme";
  import { currentRoute } from "./stores/route";
  import { selectedPlaygroundTab, playgroundTabs } from "./stores/playground";
  import { sidebarOpen, sidebarWidth } from "./stores/sidebar";

  // svelte-spa-router's types predate Svelte 5 (loadingComponent wants the
  // old class-component ComponentType); the cast is safe since Router.svelte
  // just instantiates whatever component object it's given.
  const RouteLoading = RouteLoadingImpl as unknown as ComponentType<SvelteComponent>;

  // Routes are lazy-loaded so their (and their dependencies') code isn't part
  // of the initial bundle; each becomes its own chunk fetched on first visit.
  // loadingComponent covers the (usually brief) fetch with a themed
  // placeholder instead of a blank/white flash.
  const routes = {
    "/": wrap({ asyncComponent: () => import("./routes/Activity.svelte"), loadingComponent: RouteLoading }),
    "/playground": AlwaysMountedStub,
    "/help": AlwaysMountedStub,
    "/models": wrap({ asyncComponent: () => import("./routes/ModelsDash.svelte"), loadingComponent: RouteLoading }),
    "/models/:id": wrap({ asyncComponent: () => import("./routes/ModelDetail.svelte"), loadingComponent: RouteLoading }),
    "/logs": wrap({ asyncComponent: () => import("./routes/LogViewer.svelte"), loadingComponent: RouteLoading }),
    "/activity": wrap({ asyncComponent: () => import("./routes/Activity.svelte"), loadingComponent: RouteLoading }),
    "/settings": wrap({ asyncComponent: () => import("./routes/Settings.svelte"), loadingComponent: RouteLoading }),
    "/performance": wrap({ asyncComponent: () => import("./routes/Performance.svelte"), loadingComponent: RouteLoading }),
    "/hardware": wrap({ asyncComponent: () => import("./routes/Hardware.svelte"), loadingComponent: RouteLoading }),
    "/tailcat": wrap({ asyncComponent: () => import("./routes/Tailcat.svelte"), loadingComponent: RouteLoading }),
    "*": wrap({ asyncComponent: () => import("./routes/Activity.svelte"), loadingComponent: RouteLoading }),
  };

  const routeTitles: Record<string, string> = {
    "/playground": "Playground",
    "/help": "Help",
    "/models": "Models",
    "/activity": "Activity",
    "/logs": "Logs",
    "/settings": "Settings",
    "/performance": "Performance",
    "/hardware": "Hardware",
    "/tailcat": "Tailcat",
  };

  const routeDescriptions: Record<string, string> = {
    "/activity": "Track inference requests, token usage, and throughput.",
    "/models": "Manage local and peer models, placement, and inference profiles.",
    "/playground": "Try your models across modalities.",
    "/performance": "Monitor GPU and system resources over time.",
    "/hardware": "Inspect the system, processors, and accelerators on this server.",
    "/logs": "Watch proxy, upstream, and HTTP logs.",
    "/tailcat": "Connect peers and share access to models.",
    "/settings": "Manage your workspace preferences.",
    "/help": "Ask the docs or look up how FancyLM works.",
  };

  const modes = [
    { value: "light", label: "Light", icon: Sun },
    { value: "dark", label: "Dark", icon: Moon },
    { value: "system", label: "System", icon: Monitor },
  ] as const;
  let path = $derived($currentRoute === "/" ? "/activity" : $currentRoute);
  let sectionTitle = $derived(path.startsWith("/models/") ? "Model details" : routeTitles[path] ?? "Activity");
  let sectionDescription = $derived(routeDescriptions[path]);
  let playgroundTabLabel = $derived(playgroundTabs.find((t) => t.id === $selectedPlaygroundTab)?.label ?? "Chat");
  let mainContent: HTMLElement | undefined = $state();

  // While inference is paused a banner is fixed across the top of the window.
  // --banner-h pushes the layout, including the fixed sidebar, down by its
  // height; it is 0px otherwise.
  let bannerHeight = $derived($inferencePaused ? "2.25rem" : "0px");
  let resuming = $state(false);

  async function handleResume(): Promise<void> {
    resuming = true;
    try {
      await resumeInference();
    } catch (error) {
      console.error(error);
    } finally {
      resuming = false;
    }
  }

  const noProfileValue = "__none__";

  async function handleProfileChange(value: string): Promise<void> {
    try {
      await setActiveProfile(value === noProfileValue ? null : value);
    } catch (error) {
      console.error(error);
    }
  }

  function handleRouteLoaded(event: { detail: { route: string | RegExp; location?: string } }) {
    const route = event.detail.route;
    // Prefer the actual URL path so parameterised routes (e.g. /models/:id)
    // are reflected accurately in currentRoute for sidebar highlighting.
    const loc = event.detail.location;
    const nextRoute = loc ?? (typeof route === "string" ? route : "/");
    if (nextRoute !== $currentRoute) mainContent?.scrollTo({ top: 0, left: 0 });
    currentRoute.set(nextRoute);
  }

  $effect(() => {
    document.documentElement.classList.toggle("dark", $isDarkMode);
  });

  $effect(() => {
    const el = document.documentElement;
    if ($themeName === "default") el.removeAttribute("data-theme");
    else el.setAttribute("data-theme", $themeName);
  });

  $effect(() => {
    const icon = $connectionState === "connecting" ? "\u{1F7E1}" : $connectionState === "connected" ? "\u{1F7E2}" : "\u{1F534}";
    document.title = `${icon} ${sectionTitle} · ${$appTitle}`;
  });

  // Playground and Help are always mounted (rather than routed) so they keep
  // their state when the user navigates away -- a chat that is still streaming
  // survives a look at the logs. Both are still lazy-loaded on app start so
  // their dependencies (chat markdown/KaTeX/highlight.js rendering) don't
  // block the initial page load.
  let PlaygroundComponent = $state<Component | null>(null);
  let HelpComponent = $state<Component | null>(null);

  // helpagent.disable in the config hides Help; a bookmarked /help goes home.
  $effect(() => {
    if (!$helpAgentEnabled && $currentRoute === "/help") replace("/");
  });

  onMount(() => {
    const cleanupScreenWidth = initScreenWidth();
    const cleanupSystemTheme = initSystemThemeListener();
    enableAPIEvents(true);
    checkPerformanceEnabled();
    import("./routes/Playground.svelte").then((m) => {
      PlaygroundComponent = m.default;
    });
    import("./routes/Help.svelte").then((m) => {
      HelpComponent = m.default;
    });

    return () => {
      cleanupScreenWidth();
      cleanupSystemTheme();
      enableAPIEvents(false);
    };
  });
</script>

<Tooltip.Provider>
  {#if $inferencePaused}
    <div
      role="status"
      class="fixed inset-x-0 top-0 z-30 flex h-9 items-center justify-center gap-2 border-b border-warning/35 bg-[var(--warning-surface)] px-4 text-sm font-medium text-[var(--warning-text)]"
    >
      <Pause class="size-4 shrink-0" />
      <span class="truncate">
        Inference is paused.<span class="hidden sm:inline">{" "}All inference requests are rejected until you resume.</span>
      </span>
      <button
        type="button"
        class="ml-1 flex h-6 shrink-0 items-center gap-1 rounded-md border border-current/35 px-2 text-xs font-semibold hover:bg-warning/15 disabled:opacity-60"
        onclick={handleResume}
        disabled={resuming}
      >
        {#if resuming}
          <Loader2 class="size-3 animate-spin" />
        {:else}
          <Play class="size-3" />
        {/if}
        Resume
      </button>
    </div>
  {/if}
  <Sidebar.Provider
    class="pt-(--banner-h)"
    style="--banner-h: {bannerHeight};"
    open={$sidebarOpen}
    onOpenChange={(v) => sidebarOpen.set(v)}
    width={$sidebarWidth}
    onWidthChange={(w) => sidebarWidth.set(w)}
  >
    <button
      type="button"
      class="sr-only focus:not-sr-only focus:fixed focus:top-10 focus:left-3 focus:z-50 focus:rounded-md focus:bg-primary focus:px-4 focus:py-2 focus:text-primary-foreground"
      onclick={() => mainContent?.focus()}
    >
      Skip to content
    </button>
    <AppSidebar />
    <Sidebar.Inset class="h-[calc(100dvh-var(--banner-h))] min-w-0 overflow-hidden">
      <header class="shrink-0 border-b bg-card">
        <div class="workspace-page flex min-h-16 flex-wrap items-center gap-2 px-3 py-2 sm:min-h-22 sm:flex-nowrap sm:gap-4 sm:px-6 xl:px-8">
          <Sidebar.Trigger class="size-9 shrink-0 border border-border bg-card text-muted-foreground hover:text-foreground" />
          <div class="min-w-0 flex-1">
            <h1 class="truncate pb-0 text-lg font-semibold tracking-tight sm:text-[1.8rem] sm:leading-tight">{sectionTitle}</h1>
            {#if sectionDescription}
              <p class="mt-0.5 hidden text-sm text-muted-foreground sm:block">{sectionDescription}</p>
            {/if}
          </div>
          {#if $currentRoute === "/playground"}
            <DropdownMenu.Root>
              <DropdownMenu.Trigger
                class="flex min-h-9 min-w-0 max-w-28 items-center gap-1 rounded-md border bg-card px-2 hover:bg-muted sm:hidden"
                aria-label="Switch playground tab"
              >
                <span class="truncate text-sm font-semibold">{playgroundTabLabel}</span>
                <ChevronDown class="text-muted-foreground size-4 shrink-0" />
              </DropdownMenu.Trigger>
              <DropdownMenu.Content align="start" class="min-w-44">
                {#each playgroundTabs as tab (tab.id)}
                  <DropdownMenu.Item class="gap-2 py-2 text-base" onSelect={() => selectedPlaygroundTab.set(tab.id)}>
                    <Check
                      class="size-4 {$selectedPlaygroundTab === tab.id ? '' : 'invisible'}"
                    />
                    {tab.label}
                  </DropdownMenu.Item>
                {/each}
              </DropdownMenu.Content>
            </DropdownMenu.Root>
          {/if}
          {#if $currentRoute === "/performance"}
            <a
              href="https://github.com/mostlygeek/llama-swap/discussions/771"
              target="_blank"
              rel="noopener noreferrer"
              title="Performance monitoring is experimental. Share feedback in discussion #771."
              class="hidden shrink-0 items-center gap-1 rounded-md border border-warning/30 bg-[var(--warning-surface)] px-2 py-1 text-xs font-medium text-[var(--warning-text)] hover:underline md:inline-flex"
            >
              <FlaskConical class="size-3.5" aria-label="Experimental" />
              <span>Experimental</span>
            </a>
          {/if}
          {#if $profiles.length > 0}
            <div class={[
              "flex min-w-0 shrink-0 items-center gap-2",
              path === "/playground" && "max-sm:order-last max-sm:w-full max-sm:pl-11",
            ]}>
              <span class="hidden text-xs text-muted-foreground lg:inline">Profile</span>
              <Select.Root
                type="single"
                value={$activeProfile ?? noProfileValue}
                onValueChange={(value) => value && void handleProfileChange(value)}
              >
                <Select.Trigger
                  class="max-w-23 min-w-0 sm:w-36 sm:max-w-none [&>span]:truncate"
                  aria-label="Active profile"
                  disabled={$pendingProfileSwitch !== undefined}
                >
                  {$activeProfile ?? "None"}
                </Select.Trigger>
                <Select.Content>
                  <Select.Item value={noProfileValue}>None</Select.Item>
                  {#each $profiles as profile (profile.id)}
                    <Select.Item value={profile.id}>{profile.id}</Select.Item>
                  {/each}
                </Select.Content>
              </Select.Root>
            </div>
          {/if}
          <DropdownMenu.Root>
            <DropdownMenu.Trigger
              class="grid size-9 shrink-0 place-items-center rounded-md border bg-card text-muted-foreground hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
              aria-label="Appearance"
            >
              {#if $themeMode === "system"}
                <Monitor class="size-4" />
              {:else if $isDarkMode}
                <Moon class="size-4" />
              {:else}
                <Sun class="size-4" />
              {/if}
            </DropdownMenu.Trigger>
            <DropdownMenu.Content align="end">
              <DropdownMenu.Label>Appearance</DropdownMenu.Label>
              <DropdownMenu.RadioGroup value={$themeMode} onValueChange={(value) => themeMode.set(value as ThemeMode)}>
                {#each modes as mode (mode.value)}
                  <DropdownMenu.RadioItem value={mode.value}>
                    <mode.icon class="size-4" />
                    {mode.label}
                  </DropdownMenu.RadioItem>
                {/each}
              </DropdownMenu.RadioGroup>
            </DropdownMenu.Content>
          </DropdownMenu.Root>
        </div>
      </header>

      <main bind:this={mainContent} tabindex="-1" class="workspace-main min-h-0 flex-1 overflow-auto px-3 py-3 sm:px-6 sm:py-5 xl:px-8">
        <div class="workspace-page h-full" class:hidden={$currentRoute !== "/playground"}>
          {#if PlaygroundComponent}
            <PlaygroundComponent />
          {:else}
            <RouteLoading />
          {/if}
        </div>
        {#if $helpAgentEnabled}
          <div class="workspace-page h-full" class:hidden={$currentRoute !== "/help"}>
            {#if HelpComponent}
              <HelpComponent />
            {:else}
              <RouteLoading />
            {/if}
          </div>
        {/if}
        <div class="workspace-page h-full" class:hidden={$currentRoute === "/playground" || $currentRoute === "/help"}>
          <Router {routes} on:routeLoaded={handleRouteLoaded} />
        </div>
      </main>
    </Sidebar.Inset>
  </Sidebar.Provider>
</Tooltip.Provider>
