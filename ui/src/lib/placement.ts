export type GPUCard = {
  id: string;
  index: number;
  name: string;
  totalMiB: number;
  freeMiB: number;
  stale: boolean;
};

export type ModelRuntime = {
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
