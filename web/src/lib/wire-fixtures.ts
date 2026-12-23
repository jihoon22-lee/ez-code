// For tests: the keys every Daemon sends and most tests are not about, all
// empty or off, so a fixture names only what it is about.
import type { Provider, ProviderCapabilities } from "./types";
import type { TaskRow } from "./work";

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

export const baseTask = {
  id: "t1",
  number: 1,
  title: "로그인 고치기",
  status: "todo",
  priority: 0,
  author: "user",
  revision: 1,
  created: 1,
  updated: 1,
  links: [],
} satisfies TaskRow;
