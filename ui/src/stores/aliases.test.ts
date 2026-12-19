import { get } from "svelte/store";
import { afterEach, expect, it, vi } from "vitest";
import { aliasCatalog, editAlias, loadAliases } from "./aliases";
import { modelsDashTabs } from "./modelDisplay";

afterEach(() => {
  vi.unstubAllGlobals();
});

it("sends a rename and reassignment as one edit and updates the tab count", async () => {
  const before = { name: "chat", target: "local" };
  const after = { name: "fancylm:text:large", target: "office/qwen" };
  const fetch = vi.fn().mockResolvedValue(Response.json({
    aliases: { [after.name]: after.target }, defaults: { chat: "local" }, targets: [],
  }));
  vi.stubGlobal("fetch", fetch);
  await editAlias(before, after);
  expect(fetch).toHaveBeenCalledWith("/api/aliases", {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ before, after }),
  });
  expect(get(modelsDashTabs)).toContainEqual({ id: "aliases", label: "Aliases", count: 1 });
  expect(get(aliasCatalog).defaults).toEqual({ chat: "local" });
});

it("ignores a late listing that predates a successful deletion", async () => {
  const read = Promise.withResolvers<Response>();
  vi.stubGlobal("fetch", vi.fn().mockReturnValueOnce(read.promise)
    .mockResolvedValueOnce(Response.json({ aliases: {}, targets: [] })));
  const listing = loadAliases();
  await editAlias({ name: "chat", target: "local" });
  read.resolve(Response.json({ aliases: { chat: "local" }, targets: [] }));
  await listing;
  expect(get(aliasCatalog).aliases).toEqual({});
});

it("reports server validation errors without changing the catalog", async () => {
  const initial = get(aliasCatalog);
  vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("Name already used", { status: 400 })));
  await expect(editAlias(undefined, { name: "local", target: "chat" })).rejects.toThrow("Name already used");
  expect(get(aliasCatalog)).toBe(initial);
});
