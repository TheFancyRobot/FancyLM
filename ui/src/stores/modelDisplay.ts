import { derived } from "svelte/store";
import { groupModelsByPeer } from "../lib/modelUtils";
import { models, peerStatus, profiles, selectorModels } from "./api";
import { aliasCatalog } from "./aliases";
import { persistentStore } from "./persistent";

export const showUnlistedModels = persistentStore<boolean>(
  "models-dash-show-unlisted",
  false,
);

// Models list view: group local models into capability-derived class
// sections (true, the default) or show one unified list (false). Persisted so
// the dashboard opens the way it was last left.
export const groupByClass = persistentStore<boolean>(
  "models-dash-group-by-class",
  true,
);

// Sections the user collapsed on the Models list, keyed by stable section id
// (class name, "local", "peer:<id>"). Missing/false
// means expanded; sections default open. Persisted so a collapsed Chat
// section stays collapsed across route changes and reloads.
export const collapsedSections = persistentStore<Record<string, boolean>>(
  "models-dash-collapsed-sections",
  {},
);

// Show a curated set of capability badges (context window, vision, tools) on
// each Models list row. On by default; turn off in Settings for a denser list.
export const showCapabilityTags = persistentStore<boolean>(
  "models-dash-show-capability-tags",
  true,
);

export type ModelsDashTab = "local" | "aliases" | "peers" | "selectors" | "profiles";

// Tab last shown on the Models list. Persisted so returning to the page (or
// coming back from a model's detail page) lands on the same tab.
export const modelsDashTab = persistentStore<ModelsDashTab>(
  "models-dash-tab",
  "local",
);

export const visibleModels = derived([models, showUnlistedModels], ([$models, showUnlisted]) =>
  showUnlisted ? $models : $models.filter((model) => !model.unlisted),
);
export const localModels = derived(visibleModels, (visible) => visible.filter((model) => !model.peerID));
// Keep configured peers visible even when their catalog is empty or failed to load.
export const peerGroups = derived([visibleModels, peerStatus], ([visible, status]) =>
  groupModelsByPeer(visible, Object.keys(status)),
);

export const modelsDashTabs = derived(
  [visibleModels, localModels, peerGroups, selectorModels, profiles, aliasCatalog],
  ([visible, local, peers, selectors, profiles, catalog]) => {
    const tabs: { id: ModelsDashTab; label: string; count: number }[] = [];
    if (local.length) tabs.push({ id: "local", label: "Local", count: local.length });
    if (peers.length) tabs.push({ id: "peers", label: "Peers", count: visible.length - local.length });
    if (!tabs.length && !selectors.length && !profiles.length) tabs.push({ id: "local", label: "Local", count: 0 });
    tabs.push({
      id: "aliases", label: "Aliases", count: Object.keys(catalog?.aliases ?? {}).length,
    });
    if (selectors.length) tabs.push({ id: "selectors", label: "Selectors", count: selectors.length });
    if (profiles.length) tabs.push({ id: "profiles", label: "Profiles", count: profiles.length });
    return tabs;
  },
);

// Keep the stored choice so it returns when its tab becomes available again.
export const currentModelsDashTab = derived([modelsDashTabs, modelsDashTab], ([tabs, selected]) =>
  tabs.some((tab) => tab.id === selected) ? selected : tabs[0].id,
);
