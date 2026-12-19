import { writable } from "svelte/store";
import { apiUrl } from "../lib/apiPath";
import type { ModelOption } from "../lib/modelUtils";

export type Alias = { name: string; target: string };
type AliasCatalog = {
  aliases: Record<string, string> | null;
  defaults: Record<string, string> | null;
  targets: ModelOption[];
};

export const aliasCatalog = writable<AliasCatalog>();
export const aliasLoadError = writable("");
let revision = 0;

async function request(edit?: { before?: Alias; after?: Alias }) {
  const current = ++revision;
  const response = await fetch(apiUrl("/api/aliases"), edit ? {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(edit),
  } : {});
  if (!response.ok) {
    if (edit && response.status === 409) void loadAliases();
    throw new Error((await response.text()).trim() || "Unable to update aliases");
  }
  const catalog: AliasCatalog = await response.json();
  if (current !== revision) return;
  catalog.targets.sort((a, b) => a.group.localeCompare(b.group) || a.value.localeCompare(b.value, undefined, { numeric: true }));
  aliasCatalog.set(catalog);
  aliasLoadError.set("");
}

export async function loadAliases() {
  try {
    await request();
  } catch (error) {
    aliasLoadError.set(error instanceof Error ? error.message : String(error));
  }
}

export function editAlias(before?: Alias, after?: Alias) {
  return request({ before, after });
}
