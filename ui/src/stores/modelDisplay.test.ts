import { get } from "svelte/store";
import { afterEach, describe, expect, it } from "vitest";
import { models, peerStatus } from "./api";
import { currentModelsDashTab, modelsDashTab, modelsDashTabs } from "./modelDisplay";

afterEach(() => {
  models.set([]);
  peerStatus.set({});
  modelsDashTab.set("local");
});

describe("models dashboard navigation", () => {
  it("falls back when the last peer leaves and restores the saved tab when it returns", () => {
    modelsDashTab.set("peers");
    peerStatus.set({ office: { id: "office", models: 0 } });
    expect(get(currentModelsDashTab)).toBe("peers");
    expect(get(modelsDashTabs)).toEqual([{ id: "peers", label: "Peers", count: 0 }, { id: "aliases", label: "Aliases", count: 0 }]);

    peerStatus.set({});
    expect(get(currentModelsDashTab)).toBe("local");
    expect(get(modelsDashTab)).toBe("peers");

    models.set([{ id: "office/chat", peerID: "office", state: "ready", name: "", description: "", unlisted: false }]);
    expect(get(currentModelsDashTab)).toBe("peers");
    expect(get(modelsDashTabs)).toEqual([{ id: "peers", label: "Peers", count: 1 }, { id: "aliases", label: "Aliases", count: 0 }]);
  });

  it("chooses Peers when the saved Local tab has no models", () => {
    peerStatus.set({ office: { id: "office", models: 0 } });
    expect(get(currentModelsDashTab)).toBe("peers");
    expect(get(modelsDashTab)).toBe("local");
  });
});
