import { get } from "svelte/store";
import { afterEach, expect, it, vi } from "vitest";

afterEach(() => {
  vi.unstubAllGlobals();
  vi.resetModules();
});

function mockStorage() {
  const storage = new Map<string, string>();
  vi.stubGlobal("window", {});
  vi.stubGlobal("localStorage", {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => storage.set(key, value),
  });
  return storage;
}

it.each([
  [undefined, undefined, "FancyLM"],
  ["llama-swap", undefined, "FancyLM"],
  [undefined, "llama-swap", "FancyLM"],
  ["FancyLLM", undefined, "FancyLM"],
  ["My models", undefined, "My models"],
  ["llama-swap", "My models", "My models"],
])("restores the title from legacy %s and namespaced %s", async (legacy, current, expected) => {
  const storage = mockStorage();
  if (legacy) storage.set("app-title", JSON.stringify(legacy));
  if (current) storage.set("fancylm:app-title", JSON.stringify(current));

  const { appTitle } = await import("./theme");
  expect(get(appTitle)).toBe(expected);
  expect(storage.get("fancylm:app-title")).toBe(JSON.stringify(expected));
});

it.each(["llama-swap", "FancyLLM"])("keeps a later edit to %s across reloads", async (title) => {
  const storage = mockStorage();
  storage.set("fancylm:app-title", JSON.stringify(title));
  const { appTitle } = await import("./theme");
  expect(get(appTitle)).toBe("FancyLM");
  appTitle.set(title);

  vi.resetModules();
  const reloaded = await import("./theme");
  expect(get(reloaded.appTitle)).toBe(title);
});
