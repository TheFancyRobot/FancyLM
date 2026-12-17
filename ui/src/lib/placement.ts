export type GPUCard = {
  id: string;
  index: number;
  name: string;
  totalMiB: number;
  freeMiB: number;
  stale: boolean;
};

export type PolyStrataSplit = {
  gpuCount?: number;
  minGpuCount?: number;
  vramMiB?: number;
};

export type ModelRuntime = {
  hybrid?: { cpuLayers: number; hostMiB: number; cacheMiB: number; moe: boolean };
  splitEngine?: string;
  polystrataDefault?: PolyStrataSplit;
  polystrataOverride?: PolyStrataSplit;
  state?: string;
  automatic?: boolean;
  engine?: string;
  engineOptions?: string[];
  engineOverride?: string;
  defaultEngine?: string;
  path?: string;
  labelOverride?: string;
  defaultLabel?: string;
  cards?: Record<string, number>;
  startupVramMiB?: Record<string, number>;
  seconds: number;
  source: "override" | "model" | "default";
  active: number;
  expiresAt?: string;
  waiting?: string;
};

export type Placement = {
  simulated: boolean;
  cards: GPUCard[];
  models: Record<string, ModelRuntime>;
  time: string;
};

export const gib = (mib: number) => (mib / 1024).toLocaleString(undefined, {maximumFractionDigits: 2});

export function isAutomaticEngine(runtime: ModelRuntime, engine: string): boolean {
  return engine === "auto" || (engine === "" && runtime.automatic === true);
}

export function showSplitSettings(runtime: ModelRuntime, engine: string): boolean {
  const { engineOptions, defaultEngine, splitEngine } = runtime;
  if (!engineOptions || defaultEngine === splitEngine || engine === splitEngine) return true;
  return isAutomaticEngine(runtime, engine) && !!splitEngine && engineOptions.includes(splitEngine);
}
