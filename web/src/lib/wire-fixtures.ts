// For tests: the keys every Daemon sends and most tests are not about, all
// empty or off, so a fixture names only what it is about.
import type { Provider, ProviderCapabilities } from "./types";

export const baseCapabilities: ProviderCapabilities = {
  nativeInputs: false,
  jobs: false,
  jobCancellation: false,
  nativeFirstToken: false,
  modelSpeed: false,
  manageSessions: false,
  verifiedDistribution: false,
  todoTool: false,
  reasons: {},
};

export const baseProvider = {
  management: "",
  executable: "",
  profile: "",
  nativeConfig: "",
  allowEnv: null,
  startupPolicy: "",
  pluginPolicy: "",
  inheritPath: true,
  todoTool: false,
  demoProfile: false,
  defaultModel: "",
  variants: null,
  modelSpeeds: null,
  capabilities: baseCapabilities,
  pid: 0,
} satisfies Partial<Provider>;
