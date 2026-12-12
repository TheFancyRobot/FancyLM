<script lang="ts">
  import { untrack } from "svelte";
  import type { ActivityLogEntry, ActivityStatsData } from "../lib/types";
  import { activityRevision, getActivity, getActivityStats, inflightRequestEntries } from "../stores/api";
  import { connectionState } from "../stores/theme";
  import { persistentStore } from "../stores/persistent";
  import {
    activeFilterCount,
    emptyActivityFilters,
    normalizeActivityFilters,
    type ActivityFilters,
  } from "../lib/activityFilters";
  import ActivityStats from "../components/ActivityStats.svelte";
  import ActivityTable from "../components/ActivityTable.svelte";
  import { Button } from "$lib/components/ui/button/index.js";
  import { CircleAlert, RefreshCw, WifiOff } from "@lucide/svelte";

  const storedPageSize = persistentStore<number>("activity-page-size", 25);
  const storedFilters = persistentStore<ActivityFilters>(
    "activity-filters",
    emptyActivityFilters()
  );

  let rows = $state<ActivityLogEntry[]>([]);
  let stats = $state<ActivityStatsData | null>(null);
  let refreshFailed = $state(false);
  let page = $state(1);
  let limit = $state($storedPageSize);
  let sort = $state("time");
  let order = $state<"asc" | "desc">("desc");
  let total = $state(0);
  let totalPages = $state(0);
  // svelte-ignore state_referenced_locally
  let filters = $state<ActivityFilters>(normalizeActivityFilters($storedFilters));
  let requestID = 0;
  let refreshTimer: ReturnType<typeof setTimeout> | null = null;
  let lastRefresh = 0;

  async function refreshActivity() {
    if (refreshTimer !== null) {
      clearTimeout(refreshTimer);
      refreshTimer = null;
    }
    lastRefresh = Date.now();
    const id = ++requestID;
    try {
      const [activity, activityStats] = await Promise.all([
        getActivity({ page, limit, sort, order, filters }),
        // Stats stay unfiltered: the cards describe all recorded activity, not
        // the current table view.
        getActivityStats(),
      ]);
      if (id !== requestID) return;
      rows = activity.data;
      total = activity.total;
      totalPages = activity.total_pages;
      stats = activityStats;
      refreshFailed = false;
    } catch (error) {
      if (id !== requestID) return;
      refreshFailed = true;
      console.error("Failed to refresh activity:", error);
    }
  }

  function setPage(nextPage: number) {
    page = nextPage;
  }

  function setPageSize(nextLimit: number) {
    limit = nextLimit;
    page = 1;
    storedPageSize.set(nextLimit);
  }

  function setSort(nextSort: string, nextOrder: "asc" | "desc") {
    sort = nextSort;
    order = nextOrder;
    page = 1;
  }

  function setFilters(nextFilters: ActivityFilters) {
    filters = nextFilters;
    page = 1;
    storedFilters.set(nextFilters);
  }

  // scheduleRefresh throttles SSE-driven refreshes to one per second; a
  // user-driven refreshActivity cancels any pending timer.
  function scheduleRefresh() {
    if (refreshTimer !== null) return;
    const wait = Math.max(0, 1000 - (Date.now() - lastRefresh));
    refreshTimer = setTimeout(() => {
      refreshTimer = null;
      refreshActivity();
    }, wait);
  }

  // Refresh immediately on connect and when the user changes paging/sorting.
  $effect(() => {
    if ($connectionState !== "connected") return;
    page;
    limit;
    sort;
    order;
    filters;
    untrack(() => {
      refreshActivity();
    });
  });

  // New activity only changes what page 1 shows; skip SSE-driven refreshes
  // while browsing older pages. seenRevision keeps the effect's initial run
  // (and re-runs from other deps) from scheduling a redundant fetch.
  let seenRevision = $activityRevision;
  $effect(() => {
    if ($connectionState !== "connected") return;
    const revision = $activityRevision;
    untrack(() => {
      if (revision === seenRevision) return;
      seenRevision = revision;
      if (page === 1) scheduleRefresh();
    });
  });

  $effect(() => {
    return () => {
      if (refreshTimer !== null) clearTimeout(refreshTimer);
      requestID++;
    };
  });
</script>

<div class="space-y-4 pb-5">
  {#if $connectionState === "disconnected" || refreshFailed}
    <div
      role="status"
      class="flex flex-wrap items-center gap-x-3 gap-y-2 rounded-lg border border-warning/30 bg-[var(--warning-surface)] px-3 py-2 text-sm text-[var(--warning-text)] sm:px-4"
    >
      {#if $connectionState === "disconnected"}
        <WifiOff class="size-4 shrink-0" aria-hidden="true" />
        <span>{stats ? "Disconnected. Showing the last received activity." : "Activity is unavailable while the server is disconnected."}</span>
      {:else}
        <CircleAlert class="size-4 shrink-0" aria-hidden="true" />
        <span>{stats ? "Couldn’t refresh activity. Showing the last received results." : "Couldn’t load activity."}</span>
        <Button variant="ghost" size="sm" class="ml-auto" onclick={refreshActivity}>
          <RefreshCw class="size-3.5" /> Retry
        </Button>
      {/if}
    </div>
  {/if}

  <ActivityStats {stats} />

  <ActivityTable
    metrics={rows}
    inflightRequests={$inflightRequestEntries}
    storagePrefix="activity"
    showModelColumn={true}
    showPagination={true}
    {page}
    {limit}
    {total}
    totalPages={totalPages}
    onPageChange={setPage}
    onPageSizeChange={setPageSize}
    {sort}
    {order}
    onSortChange={setSort}
    {filters}
    onFiltersChange={setFilters}
    title="Request history"
    emptyMessage={!stats
      ? refreshFailed || $connectionState === "disconnected" ? "Request history is unavailable." : "Loading request history…"
      : activeFilterCount(filters) > 0 ? "No requests match these filters." : "No requests recorded on this page."}
  />
</div>
