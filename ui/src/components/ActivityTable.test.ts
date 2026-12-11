import { render } from "svelte/server";
import { describe, expect, it } from "vitest";
import ActivityTable from "./ActivityTable.svelte";
import type { ActivityLogEntry } from "../lib/types";

describe("ActivityTable HTTP status", () => {
  it.each([
    [200, "HTTP 200", "200"],
    [500, "HTTP 500", "500"],
    [0, "No HTTP status", "—"],
  ] as const)("renders the status cell for %i", (status, label, text) => {
    const entry: ActivityLogEntry = {
      id: 1,
      timestamp: "2026-06-01T12:00:00Z",
      model: "chat",
      src: "local",
      req_path: "/v1/chat/completions",
      resp_content_type: "application/json",
      resp_status_code: status,
      duration_ms: 100,
      has_capture: false,
      tokens: {
        cache_tokens: 0, draft_tokens: 0, draft_acc_tokens: 0, draft_rounds: 0,
        input_tokens: 1, output_tokens: 1, prompt_per_second: 10, tokens_per_second: 10,
      },
    };

    const { body } = render(ActivityTable, {
      props: { metrics: [entry], storagePrefix: "activity", showInflight: false },
    });
    expect(body).toMatch(new RegExp(`aria-label="${label}"[^>]*>\\s*${text}\\s*</span>`));
  });
});
