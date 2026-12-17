import { describe, expect, it } from "vitest";
import { showSplitSettings, type ModelRuntime } from "./placement";

describe("showSplitSettings", () => {
  const runtime: ModelRuntime = {
    active: 0, seconds: 300, source: "model",
    defaultEngine: "llama.cpp", automatic: true,
    engineOptions: ["llama.cpp", "xolotl"], splitEngine: "xolotl",
    polystrataDefault: {}, polystrataOverride: { gpuCount: 3 },
  };

  it("shows the saved Xolotl split in Automatic mode and on explicit selection", () => {
    expect(showSplitSettings(runtime, "")).toBe(true);
    expect(showSplitSettings(runtime, "xolotl")).toBe(true);
    expect(showSplitSettings(runtime, "llama.cpp")).toBe(false);
  });

  it("requires the split engine to be available in Automatic mode", () => {
    expect(showSplitSettings({ ...runtime, engineOptions: ["llama.cpp"] }, "")).toBe(false);
    expect(showSplitSettings({ ...runtime, automatic: false }, "")).toBe(false);
  });

  it("keeps the configured PolyStrata split visible without a selector", () => {
    expect(showSplitSettings({ ...runtime, defaultEngine: "polystrata", splitEngine: "polystrata", engineOptions: undefined }, "")).toBe(true);
  });
});
