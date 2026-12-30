import { ref } from "vue";

export type Platform = "workbuddy" | "trae";
export type AuthStatus = "valid" | "expiring" | "expired" | "unknown";
export type CheckinStatus = "ok" | "already" | "auth_expired" | "error";
export type ToastMode = "summary" | "error_only" | "off";
export type TriggerType = "auto" | "catchup" | "manual";

export type Account = {
  id: string;
  platform: Platform;
  label: string;
  externalId?: string;
  deviceId?: string;
  enabled: boolean;
  authStatus: AuthStatus;
  tokenExpiresAt?: number;
  lastCheckinDate?: string;
  lastCheckinStatus?: CheckinStatus;
  lastCheckinAt?: number;
  lastPoints: number;
  hasPoints: boolean;
  lastDelta: number;
  lastStreakDays?: number;
  lastMessage?: string;
  lastError?: string;
  createdAt: number;
  updatedAt: number;
};

export type CheckinRecord = {
  id: string;
  accountId: string;
  platform: Platform;
  accountLabel: string;
  trigger: TriggerType;
  status: CheckinStatus;
  pointsBefore: number;
  pointsAfter: number;
  hasPoints: boolean;
  delta: number;
  streakDays?: number;
  message: string;
  durationMs: number;
  createdAt: number;
};

export type Settings = {
  scheduleTime: string;
  randomDelayMin: number;
  catchupOnWake: boolean;
  maxRetries: number;
  autoStart: boolean;
  closeToTray: boolean;
  toastMode: ToastMode;
  theme: "system" | "light" | "dark";
  density: "normal" | "compact";
};

export type PlatformSummary = {
  platform: Platform;
  total: number;
  enabled: number;
  doneToday: number;
  authExpired: number;
  totalPoints: number;
};

export type StateSnapshot = {
  version: string;
  dataDir: string;
  today: string;
  nextRunAt: number;
  nextRunText: string;
  busyAll: boolean;
  busyAccounts: string[];
  loginPlatform?: string;
  loginUrl?: string;
  settings: Settings;
  accounts: Account[];
  logs: CheckinRecord[];
  platforms: PlatformSummary[];
  totalPoints: number;
  doneToday: number;
  enabledTotal: number;
  authAlertCount: number;
  updatedAt: number;
};

type DesktopBridge = {
  State(): Promise<StateSnapshot>;
  Command(raw: string): Promise<any>;
  SetTheme?(mode: string): Promise<void>;
  SetCloseToTray?(enabled: boolean): Promise<void>;
  OpenDataDir?(): Promise<void>;
};

const host = window as Window & {
  go?: { main?: { Desktop?: DesktopBridge } };
  runtime?: { EventsOn?(event: string, cb: () => void): () => void };
};

export const state = ref<StateSnapshot>();

export async function fetchState(): Promise<StateSnapshot> {
  const bridge = host.go?.main?.Desktop;
  if (!bridge) {
    throw new Error("桌面组件未加载，请重新启动 CheckinPulse");
  }
  const snap = await bridge.State();
  state.value = snap;
  return snap;
}

export async function command<T = any>(payload: Record<string, any>): Promise<T> {
  const bridge = host.go?.main?.Desktop;
  if (!bridge) {
    throw new Error("桌面组件未加载，请重新启动 CheckinPulse");
  }
  try {
    return (await bridge.Command(JSON.stringify(payload))) as T;
  } catch (err) {
    throw err instanceof Error
      ? err
      : new Error(typeof err === "string" ? err : "桌面调用失败");
  }
}

export function setNativeTheme(mode: string) {
  try {
    host.go?.main?.Desktop?.SetTheme?.(mode);
  } catch {}
}

export function setNativeCloseToTray(enabled: boolean) {
  try {
    host.go?.main?.Desktop?.SetCloseToTray?.(enabled);
  } catch {}
}

export function openDataDir() {
  try {
    host.go?.main?.Desktop?.OpenDataDir?.();
  } catch {}
}

export function subscribeStateUpdates(cb: () => void): () => void {
  const fn = host.runtime?.EventsOn?.("state-updated", cb);
  return typeof fn === "function" ? fn : () => {};
}
