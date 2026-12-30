<script setup lang="ts">
import { h, ref, computed, onMounted, onBeforeUnmount } from "vue";
import {
  NButton,
  NMenu,
  NSwitch,
  NSelect,
  NInput,
  NInputNumber,
  NModal,
  NTabs,
  NTabPane,
  NEmpty,
} from "naive-ui";
import {
  LayoutDashboard,
  Users,
  History,
  Settings as SettingsIcon,
  Play,
  Plus,
  RefreshCw,
  FolderOpen,
  BellRing,
  Sun,
  Moon,
  Monitor,
  Trash2,
  KeyRound,
  LogIn,
} from "lucide-vue-next";
import DesktopFeedback from "./DesktopFeedback.vue";
import {
  state,
  fetchState,
  command,
  subscribeStateUpdates,
  setNativeCloseToTray,
  openDataDir,
  type Account,
  type Platform,
  type Settings,
  type CheckinStatus,
} from "./api";
import {
  confirmDialog,
  pushToast,
  themeMode,
  applyTheme,
  applyDensity,
  cycleTheme,
  themeLabel,
  type ThemeMode,
  type DensityMode,
} from "./ui";

const page = ref(0);
const loading = ref(true);
const loadError = ref("");
const working = ref(false);

const menuItems = computed(() => [
  { label: "签到概览", key: 0, icon: () => h(LayoutDashboard, { size: 16 }) },
  { label: "账号管理", key: 1, icon: () => h(Users, { size: 16 }) },
  { label: "签到日志", key: 2, icon: () => h(History, { size: 16 }) },
  { label: "设置", key: 3, icon: () => h(SettingsIcon, { size: 16 }) },
]);

const pageTitle = computed(
  () => ["签到概览", "账号管理", "签到日志", "设置"][page.value] || "CheckinPulse",
);

// 添加/重新授权弹窗状态
const showAddModal = ref(false);
const addTab = ref<"oauth" | "token">("oauth");
const reauthAccountId = ref("");
const formPlatform = ref<Platform>("workbuddy");
const formLabel = ref("");
const formDeviceId = ref("");
const formAccessToken = ref("");
const formRefreshToken = ref("");
const formUID = ref("");
const formSubmitting = ref(false);

// 编辑备注弹窗状态
const showEditModal = ref(false);
const editTarget = ref<Account | null>(null);
const editLabel = ref("");
const editDeviceId = ref("");

// 日志筛选
const logPlatform = ref<string>("all");
const logStatus = ref<string>("all");

// 设置草稿
const settingsDraft = ref<Settings>({
  scheduleTime: "08:30",
  randomDelayMin: 15,
  catchupOnWake: true,
  maxRetries: 2,
  autoStart: false,
  closeToTray: true,
  toastMode: "summary",
  theme: "system",
  density: "normal",
});

function syncSettingsDraft() {
  if (!state.value?.settings) return;
  settingsDraft.value = { ...state.value.settings };
}

let unsub: (() => void) | null = null;

async function reload() {
  try {
    await fetchState();
    loadError.value = "";
    syncSettingsDraft();
    if (state.value?.settings) {
      applyTheme(state.value.settings.theme as ThemeMode);
      applyDensity(state.value.settings.density as DensityMode);
      setNativeCloseToTray(state.value.settings.closeToTray);
    }
  } catch (e: any) {
    loadError.value = e?.message || "无法读取桌面端状态";
  } finally {
    loading.value = false;
  }
}

onMounted(async () => {
  await reload();
  unsub = subscribeStateUpdates(() => {
    fetchState().then(syncSettingsDraft).catch(() => {});
  });
});

onBeforeUnmount(() => {
  if (unsub) unsub();
});

const wbSummary = computed(() =>
  state.value?.platforms?.find((p) => p.platform === "workbuddy"),
);
const traeSummary = computed(() =>
  state.value?.platforms?.find((p) => p.platform === "trae"),
);

const filteredLogs = computed(() => {
  const list = state.value?.logs ?? [];
  return list.filter((rec) => {
    if (logPlatform.value !== "all" && rec.platform !== logPlatform.value) return false;
    if (logStatus.value !== "all" && rec.status !== logStatus.value) return false;
    return true;
  });
});

function isBusyAccount(id: string): boolean {
  return !!state.value?.busyAccounts?.includes(id);
}

function platformText(p: Platform): string {
  return p === "workbuddy" ? "WorkBuddy" : "Trae";
}

function statusBadge(acc: Account): { cls: string; text: string } {
  if (acc.authStatus === "expired") return { cls: "danger", text: "授权已失效" };
  if (acc.lastCheckinDate === state.value?.today) {
    if (acc.lastCheckinStatus === "ok") return { cls: "ok", text: "今日签到成功" };
    if (acc.lastCheckinStatus === "already") return { cls: "ok", text: "今日已签" };
    if (acc.lastCheckinStatus === "auth_expired") return { cls: "danger", text: "授权已失效" };
    if (acc.lastCheckinStatus === "error") return { cls: "warn", text: "今日失败" };
  }
  if (!acc.enabled) return { cls: "", text: "已停用" };
  if (acc.authStatus === "expiring") return { cls: "warn", text: "Token 临期" };
  return { cls: "", text: "待签到" };
}

function logStatusBadge(s: CheckinStatus): { cls: string; text: string } {
  switch (s) {
    case "ok":
      return { cls: "ok", text: "签到成功" };
    case "already":
      return { cls: "ok", text: "今日已签" };
    case "auth_expired":
      return { cls: "danger", text: "授权失效" };
    default:
      return { cls: "warn", text: "失败" };
  }
}

function triggerText(t: string): string {
  if (t === "auto") return "定时";
  if (t === "catchup") return "补签";
  return "手动";
}

function fmtTime(ts?: number): string {
  if (!ts) return "-";
  return new Date(ts * 1000).toLocaleString("zh-CN", { hour12: false });
}

function fmtExpire(ts?: number): string {
  if (!ts) return "长期 / 未知";
  const d = new Date(ts * 1000);
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")} ${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

async function checkinAll() {
  working.value = true;
  try {
    const res = await command<any>({ op: "checkin-all" });
    pushToast(
      `签到完成：成功 ${res.ok} / 已签 ${res.already} / 失效 ${res.authExpired} / 失败 ${res.failed}`,
      res.failed > 0 || res.authExpired > 0 ? "info" : "ok",
    );
    await fetchState();
  } catch (e: any) {
    pushToast(e?.message || "全部签到失败", "err");
  } finally {
    working.value = false;
  }
}

async function checkinOne(acc: Account) {
  try {
    const rec = await command<any>({ op: "checkin-one", id: acc.id });
    pushToast(
      `${acc.label}：${rec.message}`,
      rec.status === "ok" || rec.status === "already" ? "ok" : "err",
    );
    await fetchState();
  } catch (e: any) {
    pushToast(e?.message || "单账号签到失败", "err");
  }
}

function openAddModal(acc?: Account) {
  reauthAccountId.value = acc?.id ?? "";
  formPlatform.value = acc?.platform ?? "workbuddy";
  formLabel.value = acc?.label ?? "";
  formDeviceId.value = acc?.deviceId?.match(/^\d{15,16}$/)?.[0] ?? "";
  formAccessToken.value = "";
  formRefreshToken.value = "";
  formUID.value = acc?.externalId ?? "";
  addTab.value = "oauth";
  showAddModal.value = true;
}

async function submitOAuth() {
  formSubmitting.value = true;
  try {
    const acc = await command<Account>({
      op: "login-oauth",
      id: reauthAccountId.value || undefined,
      platform: formPlatform.value,
      label: formLabel.value,
      deviceId: formPlatform.value === "trae" ? formDeviceId.value : undefined,
    });
    pushToast(`已保存账号：${acc.label}`, "ok");
    showAddModal.value = false;
    await fetchState();
  } catch (e: any) {
    pushToast(e?.message || "OAuth 登录失败", "err");
  } finally {
    formSubmitting.value = false;
  }
}

async function cancelOAuth() {
  try {
    await command({ op: "cancel-login" });
  } catch {}
}

async function submitImportToken() {
  if (!formAccessToken.value.trim() && !formRefreshToken.value.trim()) {
    pushToast("请至少填写 AccessToken 或 RefreshToken", "err");
    return;
  }
  formSubmitting.value = true;
  try {
    const acc = await command<Account>({
      op: "import-token",
      id: reauthAccountId.value || undefined,
      platform: formPlatform.value,
      label: formLabel.value,
      accessToken: formAccessToken.value.trim(),
      refreshToken: formRefreshToken.value.trim(),
      deviceId: formPlatform.value === "trae" ? formDeviceId.value.trim() : undefined,
      uid: formUID.value.trim() || undefined,
    });
    pushToast(`Token 校验并保存成功：${acc.label}`, "ok");
    showAddModal.value = false;
    await fetchState();
  } catch (e: any) {
    pushToast(e?.message || "Token 校验失败", "err");
  } finally {
    formSubmitting.value = false;
  }
}

async function toggleEnabled(acc: Account, val: boolean) {
  try {
    await command({ op: "update-account", id: acc.id, enabled: val });
    await fetchState();
  } catch (e: any) {
    pushToast(e?.message || "更新状态失败", "err");
  }
}

function openEditModal(acc: Account) {
  editTarget.value = acc;
  editLabel.value = acc.label;
  editDeviceId.value = acc.deviceId?.match(/^\d{15,16}$/)?.[0] ?? "";
  showEditModal.value = true;
}

async function saveEdit() {
  if (!editTarget.value) return;
  if (editTarget.value.platform === "trae" && editDeviceId.value.trim() && !/^\d{15,16}$/.test(editDeviceId.value.trim())) {
    pushToast("Trae 设备号必须是 15～16 位数字", "err");
    return;
  }
  try {
    await command({
      op: "update-account",
      id: editTarget.value.id,
      label: editLabel.value.trim(),
      deviceId: editTarget.value.platform === "trae" ? editDeviceId.value.trim() : undefined,
    });
    pushToast("账号信息已更新", "ok");
    showEditModal.value = false;
    await fetchState();
  } catch (e: any) {
    pushToast(e?.message || "更新失败", "err");
  }
}

async function removeAccount(acc: Account) {
  const ok = await confirmDialog({
    title: "删除账号",
    message: `确定删除「${acc.label}」吗？该账号保存在本机的加密凭证将被一并移除。`,
    confirmText: "删除",
    danger: true,
  });
  if (!ok) return;
  try {
    await command({ op: "delete-account", id: acc.id });
    pushToast(`已删除账号：${acc.label}`, "ok");
    await fetchState();
  } catch (e: any) {
    pushToast(e?.message || "删除失败", "err");
  }
}

async function saveSettings() {
  try {
    const saved = await command<Settings>({
      op: "save-settings",
      settings: settingsDraft.value,
    });
    applyTheme(saved.theme as ThemeMode);
    applyDensity(saved.density as DensityMode);
    setNativeCloseToTray(saved.closeToTray);
    pushToast("设置已保存", "ok");
    await fetchState();
  } catch (e: any) {
    pushToast(e?.message || "保存设置失败", "err");
  }
}

async function testToast() {
  try {
    await command({ op: "test-toast" });
    pushToast("已发送桌面测试弹窗", "ok");
  } catch (e: any) {
    pushToast(e?.message || "测试弹窗失败", "err");
  }
}

function handleCycleTheme() {
  cycleTheme();
  settingsDraft.value.theme = themeMode.value;
}
</script>

<template>
  <DesktopFeedback />
  <div class="shell">
    <aside class="sidebar">
      <div class="brand">
        <img src="/mark.svg" alt="CheckinPulse" />
        <span>CheckinPulse</span>
      </div>
      <NMenu v-model:value="page" :options="menuItems" :indent="18" />
      <div class="sidebar-foot">
        <div>版本 {{ state?.version ?? "0.1.0" }}</div>
        <div v-if="state?.nextRunText">下次签到：{{ state.nextRunText }}</div>
      </div>
    </aside>

    <main class="workspace">
      <header class="topbar">
        <h1>{{ pageTitle }}</h1>
        <div class="topbar-actions">
          <NButton quaternary size="small" :title="'主题：' + themeLabel()" @click="handleCycleTheme">
            <template #icon>
              <Sun v-if="themeMode === 'light'" :size="15" />
              <Moon v-else-if="themeMode === 'dark'" :size="15" />
              <Monitor v-else :size="15" />
            </template>
            {{ themeLabel() }}
          </NButton>
          <NButton quaternary size="small" @click="reload">
            <template #icon><RefreshCw :size="15" /></template>
            刷新
          </NButton>
          <NButton
            type="primary"
            size="small"
            :loading="working || state?.busyAll"
            @click="checkinAll"
          >
            <template #icon><Play :size="14" /></template>
            立即全部签到
          </NButton>
        </div>
      </header>

      <div class="content">
        <div v-if="loadError" class="card" style="margin-bottom: 12px">
          <strong style="color: var(--danger-text)">{{ loadError }}</strong>
        </div>

        <div v-if="!loading && page === 0" class="content-inner">
          <div class="kpi-grid">
            <div class="card">
              <div class="kpi-label">今日签到完成</div>
              <div class="kpi-value">
                {{ state?.doneToday ?? 0 }} / {{ state?.enabledTotal ?? 0 }}
              </div>
              <div class="kpi-sub">日期：{{ state?.today }}</div>
            </div>
            <div class="card">
              <div class="kpi-label">WorkBuddy</div>
              <div class="kpi-value">{{ wbSummary?.totalPoints ?? 0 }}</div>
              <div class="kpi-sub">
                已签 {{ wbSummary?.doneToday ?? 0 }}/{{ wbSummary?.enabled ?? 0 }} · 账号 {{ wbSummary?.total ?? 0 }}
              </div>
            </div>
            <div class="card">
              <div class="kpi-label">Trae</div>
              <div class="kpi-value">{{ traeSummary?.totalPoints ?? 0 }}</div>
              <div class="kpi-sub">
                已签 {{ traeSummary?.doneToday ?? 0 }}/{{ traeSummary?.enabled ?? 0 }} · 账号 {{ traeSummary?.total ?? 0 }}
              </div>
            </div>
            <div class="card">
              <div class="kpi-label">授权告警 / 下次计划</div>
              <div class="kpi-value" :style="{ color: (state?.authAlertCount ?? 0) > 0 ? 'var(--danger-text)' : 'inherit' }">
                {{ state?.authAlertCount ?? 0 }}
              </div>
              <div class="kpi-sub">{{ state?.nextRunText || "未排程" }}</div>
            </div>
          </div>

          <div class="card">
            <div class="card-head">
              <h2>账号今日状态</h2>
              <NButton size="small" @click="openAddModal()">
                <template #icon><Plus :size="14" /></template>
                添加账号
              </NButton>
            </div>
            <NEmpty v-if="!state?.accounts?.length" description="尚未添加账号，请点击右上角「添加账号」" />
            <div v-else class="table-wrap">
              <table class="grid">
                <thead>
                  <tr>
                    <th>平台</th>
                    <th>备注</th>
                    <th>状态</th>
                    <th>当前积分</th>
                    <th>最近反馈</th>
                    <th style="text-align: right">操作</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="acc in state.accounts" :key="acc.id">
                    <td><span class="badge">{{ platformText(acc.platform) }}</span></td>
                    <td><strong>{{ acc.label }}</strong></td>
                    <td>
                      <span class="badge" :class="statusBadge(acc).cls">
                        {{ statusBadge(acc).text }}
                      </span>
                    </td>
                    <td>{{ acc.hasPoints ? acc.lastPoints : "-" }}</td>
                    <td class="muted">{{ acc.lastMessage || acc.lastError || "-" }}</td>
                    <td style="text-align: right">
                      <div class="row-actions">
                        <NButton
                          v-if="acc.authStatus === 'expired'"
                          size="tiny"
                          type="error"
                          @click="openAddModal(acc)"
                        >
                          重新授权
                        </NButton>
                        <NButton
                          size="tiny"
                          :loading="isBusyAccount(acc.id)"
                          @click="checkinOne(acc)"
                        >
                          签到
                        </NButton>
                      </div>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </div>

        <div v-else-if="!loading && page === 1" class="content-inner">
          <div class="card">
            <div class="card-head">
              <h2>多账号管理</h2>
              <NButton type="primary" size="small" @click="openAddModal()">
                <template #icon><Plus :size="14" /></template>
                添加账号
              </NButton>
            </div>
            <NEmpty v-if="!state?.accounts?.length" description="暂无账号，支持浏览器 OAuth 一键登录或手动导入 Token" />
            <div v-else class="table-wrap">
              <table class="grid">
                <thead>
                  <tr>
                    <th>启用</th>
                    <th>平台</th>
                    <th>备注名</th>
                    <th>凭证状态</th>
                    <th>过期时间</th>
                    <th>设备号 / ID</th>
                    <th>积分</th>
                    <th style="text-align: right">操作</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="acc in state.accounts" :key="acc.id">
                    <td>
                      <NSwitch
                        size="small"
                        :value="acc.enabled"
                        @update:value="(v) => toggleEnabled(acc, v)"
                      />
                    </td>
                    <td><span class="badge">{{ platformText(acc.platform) }}</span></td>
                    <td><strong>{{ acc.label }}</strong></td>
                    <td>
                      <span class="badge" :class="statusBadge(acc).cls">
                        {{ statusBadge(acc).text }}
                      </span>
                    </td>
                    <td class="muted">{{ fmtExpire(acc.tokenExpiresAt) }}</td>
                    <td class="muted">{{ acc.deviceId || acc.externalId || "-" }}</td>
                    <td>{{ acc.hasPoints ? acc.lastPoints : "-" }}</td>
                    <td style="text-align: right">
                      <div class="row-actions">
                        <NButton size="tiny" @click="openEditModal(acc)">备注</NButton>
                        <NButton size="tiny" @click="openAddModal(acc)">
                          <template #icon><KeyRound :size="12" /></template>
                          重授权
                        </NButton>
                        <NButton size="tiny" :loading="isBusyAccount(acc.id)" @click="checkinOne(acc)">测试</NButton>
                        <NButton size="tiny" type="error" quaternary @click="removeAccount(acc)">
                          <template #icon><Trash2 :size="13" /></template>
                        </NButton>
                      </div>
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </div>

        <div v-else-if="!loading && page === 2" class="content-inner">
          <div class="card">
            <div class="card-head">
              <h2>签到日志（自动脱敏）</h2>
              <div class="row-actions">
                <NSelect
                  v-model:value="logPlatform"
                  size="small"
                  style="width: 130px"
                  :options="[
                    { label: '全部平台', value: 'all' },
                    { label: 'WorkBuddy', value: 'workbuddy' },
                    { label: 'Trae', value: 'trae' },
                  ]"
                />
                <NSelect
                  v-model:value="logStatus"
                  size="small"
                  style="width: 120px"
                  :options="[
                    { label: '全部状态', value: 'all' },
                    { label: '签到成功', value: 'ok' },
                    { label: '今日已签', value: 'already' },
                    { label: '授权失效', value: 'auth_expired' },
                    { label: '失败', value: 'error' },
                  ]"
                />
              </div>
            </div>
            <NEmpty v-if="!filteredLogs.length" description="暂无匹配的签到记录" />
            <div v-else class="table-wrap">
              <table class="grid">
                <thead>
                  <tr>
                    <th>时间</th>
                    <th>平台</th>
                    <th>账号</th>
                    <th>触发</th>
                    <th>状态</th>
                    <th>积分</th>
                    <th>耗时</th>
                    <th>详情</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="rec in filteredLogs" :key="rec.id">
                    <td class="muted">{{ fmtTime(rec.createdAt) }}</td>
                    <td><span class="badge">{{ platformText(rec.platform) }}</span></td>
                    <td>{{ rec.accountLabel }}</td>
                    <td class="muted">{{ triggerText(rec.trigger) }}</td>
                    <td>
                      <span class="badge" :class="logStatusBadge(rec.status).cls">
                        {{ logStatusBadge(rec.status).text }}
                      </span>
                    </td>
                    <td>
                      {{ rec.hasPoints ? rec.pointsAfter : "-" }}
                      <span v-if="rec.delta > 0" style="color: var(--ok-text); font-size: 11px">
                        (+{{ rec.delta }})
                      </span>
                    </td>
                    <td class="muted">{{ rec.durationMs }} ms</td>
                    <td class="muted">{{ rec.message }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        </div>

        <div v-else-if="!loading && page === 3" class="content-inner">
          <div class="card">
            <div class="card-head">
              <h2>调度与防漏签</h2>
              <NButton type="primary" size="small" @click="saveSettings">保存设置</NButton>
            </div>
            <div class="form-row">
              <div class="form-row-meta">
                <strong>每日签到时间</strong>
                <span>24 小时制（HH:MM），默认 08:30</span>
              </div>
              <NInput v-model:value="settingsDraft.scheduleTime" style="width: 120px" placeholder="08:30" />
            </div>
            <div class="form-row">
              <div class="form-row-meta">
                <strong>随机延迟范围（分钟）</strong>
                <span>在计划时间后随机延迟 0 ~ N 分钟执行，降低并发特征</span>
              </div>
              <NInputNumber v-model:value="settingsDraft.randomDelayMin" :min="0" :max="60" style="width: 120px" />
            </div>
            <div class="form-row">
              <div class="form-row-meta">
                <strong>开机 / 休眠唤醒自动补签</strong>
                <span>启动或唤醒时若已过当日计划时间，自动补签未完成账号</span>
              </div>
              <NSwitch v-model:value="settingsDraft.catchupOnWake" />
            </div>
            <div class="form-row">
              <div class="form-row-meta">
                <strong>失败自动重试次数</strong>
                <span>仅对网络抖动或临时错误生效，授权失效不重试</span>
              </div>
              <NInputNumber v-model:value="settingsDraft.maxRetries" :min="0" :max="5" style="width: 120px" />
            </div>
          </div>

          <div class="card">
            <div class="card-head">
              <h2>系统集成与通知</h2>
            </div>
            <div class="form-row">
              <div class="form-row-meta">
                <strong>开机自启动（静默进托盘）</strong>
                <span>写入当前用户 HKCU\...\Run 注册表，免管理员权限，带 --minimized 参数</span>
              </div>
              <NSwitch v-model:value="settingsDraft.autoStart" />
            </div>
            <div class="form-row">
              <div class="form-row-meta">
                <strong>关闭窗口时最小化到系统托盘</strong>
                <span>关闭主窗口后继续在后台驻留并定时签到</span>
              </div>
              <NSwitch v-model:value="settingsDraft.closeToTray" />
            </div>
            <div class="form-row">
              <div class="form-row-meta">
                <strong>Windows 桌面弹窗通知策略</strong>
                <span>汇总通知 + 授权失效即时告警</span>
              </div>
              <div class="row-actions">
                <NSelect
                  v-model:value="settingsDraft.toastMode"
                  style="width: 190px"
                  :options="[
                    { label: '汇总 + 异常弹窗（推荐）', value: 'summary' },
                    { label: '仅失败 / 失效时弹窗', value: 'error_only' },
                    { label: '关闭桌面弹窗', value: 'off' },
                  ]"
                />
                <NButton size="small" @click="testToast">
                  <template #icon><BellRing :size="14" /></template>
                  测试弹窗
                </NButton>
              </div>
            </div>
            <div class="form-row">
              <div class="form-row-meta">
                <strong>外观主题与信息密度</strong>
                <span>切换浅色 / 深色 / 跟随系统与标准 / 紧凑布局</span>
              </div>
              <div class="row-actions">
                <NSelect
                  v-model:value="settingsDraft.theme"
                  style="width: 120px"
                  :options="[
                    { label: '跟随系统', value: 'system' },
                    { label: '浅色', value: 'light' },
                    { label: '深色', value: 'dark' },
                  ]"
                />
                <NSelect
                  v-model:value="settingsDraft.density"
                  style="width: 100px"
                  :options="[
                    { label: '标准', value: 'normal' },
                    { label: '紧凑', value: 'compact' },
                  ]"
                />
              </div>
            </div>
            <div class="form-row">
              <div class="form-row-meta">
                <strong>本地数据目录（DPAPI 加密存储）</strong>
                <span>{{ state?.dataDir }}</span>
              </div>
              <NButton size="small" @click="openDataDir">
                <template #icon><FolderOpen :size="14" /></template>
                打开目录
              </NButton>
            </div>
          </div>
        </div>
      </div>
    </main>
  </div>

  <!-- 添加 / 重新授权账号弹窗 -->
  <NModal
    v-model:show="showAddModal"
    preset="card"
    :title="reauthAccountId ? '重新授权账号' : '添加账号'"
    style="width: 500px; max-width: 92vw"
  >
    <div class="form-grid" style="margin-bottom: 12px">
      <div>
        <label class="field-label">平台</label>
        <NSelect
          v-model:value="formPlatform"
          :disabled="!!reauthAccountId"
          :options="[
            { label: 'WorkBuddy（腾讯 CodeBuddy 国内版）', value: 'workbuddy' },
            { label: 'Trae（字节 Trae Work 国内版）', value: 'trae' },
          ]"
        />
      </div>
      <div>
        <label class="field-label">账号备注名（可选）</label>
        <NInput v-model:value="formLabel" placeholder="例如：主力号 / 备用号" />
      </div>
      <div v-if="formPlatform === 'trae'">
        <label class="field-label">Trae 设备号 deviceId（15~16 位数字，多账号建议各自独立）</label>
        <NInput v-model:value="formDeviceId" placeholder="留空时使用服务端绑定或本机同账号的 Trae 设备号" />
      </div>
    </div>

    <NTabs v-model:value="addTab" type="segment" animated>
      <NTabPane name="oauth" tab="浏览器一键 OAuth 登录">
        <div style="padding-top: 12px; display: grid; gap: 10px">
          <div class="muted">
            点击下方按钮将拉起系统默认浏览器，在官方页面扫码或验证码登录后自动捕获凭证。
            <span v-if="formPlatform === 'trae'">（Trae 回调监听 127.0.0.1:18080）</span>
          </div>
          <div v-if="state?.loginPlatform" class="muted" style="word-break: break-all">
            正在等待浏览器完成授权...
            <NButton size="tiny" quaternary type="error" @click="cancelOAuth">取消</NButton>
          </div>
          <NButton type="primary" block :loading="formSubmitting" @click="submitOAuth">
            <template #icon><LogIn :size="15" /></template>
            打开浏览器登录
          </NButton>
        </div>
      </NTabPane>

      <NTabPane name="token" tab="手动导入 Token">
        <div class="form-grid" style="padding-top: 12px">
          <div>
            <label class="field-label">AccessToken</label>
            <NInput
              v-model:value="formAccessToken"
              type="textarea"
              :rows="2"
              placeholder="粘贴 accessToken（可与 RefreshToken 二选一或同时填写）"
            />
          </div>
          <div>
            <label class="field-label">RefreshToken（推荐填写，用于自动续期）</label>
            <NInput
              v-model:value="formRefreshToken"
              type="textarea"
              :rows="2"
              placeholder="粘贴 refreshToken"
            />
          </div>
          <div v-if="formPlatform === 'trae'">
            <label class="field-label">UserID（可选）</label>
            <NInput v-model:value="formUID" placeholder="留空时自动从 JWT 提取" />
          </div>
          <NButton type="primary" block :loading="formSubmitting" @click="submitImportToken">
            校验并保存凭证
          </NButton>
        </div>
      </NTabPane>
    </NTabs>
  </NModal>

  <!-- 编辑备注弹窗 -->
  <NModal
    v-model:show="showEditModal"
    preset="card"
    title="编辑账号信息"
    style="width: 420px; max-width: 92vw"
  >
    <div class="form-grid">
      <div>
        <label class="field-label">账号备注名</label>
        <NInput v-model:value="editLabel" />
      </div>
      <div v-if="editTarget?.platform === 'trae'">
        <label class="field-label">Trae 设备号 deviceId（15~16 位数字）</label>
        <NInput v-model:value="editDeviceId" />
      </div>
      <div class="row-actions" style="justify-content: flex-end">
        <NButton @click="showEditModal = false">取消</NButton>
        <NButton type="primary" @click="saveEdit">保存</NButton>
      </div>
    </div>
  </NModal>
</template>
