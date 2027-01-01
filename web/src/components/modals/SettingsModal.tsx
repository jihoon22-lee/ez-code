import { useEffect, useState } from "react";
import { Bell, ChevronRight, Code2, Contrast, Cpu, Globe, Keyboard, Laptop, LayoutGrid, LogOut, Monitor, Moon, Server, Sun, Trash2, UserCog } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { EXTERNAL_EDITOR_OPTIONS, type ExternalEditorPreset } from "../../lib/external-editor";
import type { LocalePreference } from "../../lib/i18n";
import { useT } from "../../lib/use-t";
import { cn } from "../../lib/utils";
import { useUIGuide } from "../../store/ui-guide";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI, type ThemeMode } from "../../store/ui-store";
import { Modal } from "../../ui/dialog";
import { Button, Input, Kbd, Switch } from "../../ui/primitives";
import { PANE_TERMS } from "../../lib/pane-terms";
import { shortcutLabel } from "../../lib/shortcuts";
import { GITHUB_HOSTS } from "../../lib/github-host";
import { GitHubServers } from "../settings/GitHubServers";
import { PushSection } from "../settings/PushSection";
import { QrPairSection } from "../settings/QrPairSection";
import { UpdateSection } from "../settings/UpdateSection";

interface BrowserEntry {
  id: string;
  name: string;
  created: number;
  expires: number;
  legacy: boolean;
}

export function SettingsModal() {
  const open = useUI((s) => s.settingsOpen);
  const updatesFirst = useUI((s) => s.settingsSection === "update");
  const setOpen = useUI((s) => s.setSettingsOpen);
  const theme = useUI((s) => s.theme);
  const setTheme = useUI((s) => s.setTheme);
  const localePref = useUI((s) => s.locale);
  const setLocale = useUI((s) => s.setLocale);
  const { t } = useT();
  const reducedMotion = useUI((s) => s.reducedMotion);
  const setReducedMotion = useUI((s) => s.setReducedMotion);
  const desktopNotifications = useUI((s) => s.desktopNotifications);
  const setDesktopNotifications = useUI((s) => s.setDesktopNotifications);
  const guide = useUIGuide("", open);
  const externalEditor = useUI((s) => s.externalEditor);
  const setExternalEditor = useUI((s) => s.setExternalEditor);
  const externalEditorTemplate = useUI((s) => s.externalEditorTemplate);
  const setExternalEditorTemplate = useUI((s) => s.setExternalEditorTemplate);
  const features = useAppStore((s) => s.features);
  const openProviders = useUI((s) => s.openProviders);
  const setPresetsDialog = useUI((s) => s.setPresetsDialog);
  const setShortcutsOpen = useUI((s) => s.setShortcutsOpen);

  async function toggleNotifications(next: boolean) {
    if (!next) {
      setDesktopNotifications(false);
      return;
    }
    if (typeof window === "undefined" || !("Notification" in window)) {
      toast("이 브라우저는 데스크톱 알림을 지원하지 않습니다", "error");
      return;
    }
    if (Notification.permission === "granted") {
      setDesktopNotifications(true);
      toast("브라우저 알림을 켰습니다", "success");
      return;
    }
    if (Notification.permission === "denied") {
      toast("브라우저에서 알림 권한이 차단되어 있습니다", "error");
      return;
    }
    const perm = await Notification.requestPermission().catch(() => "denied");
    if (perm === "granted") {
      setDesktopNotifications(true);
      toast("브라우저 알림을 켰습니다", "success");
    } else {
      setDesktopNotifications(false);
      toast("알림 권한이 허용되지 않았습니다", "info");
    }
  }
  const setAuthState = useAppStore((s) => s.setAuthState);

  const [browsers, setBrowsers] = useState<BrowserEntry[]>([]);
  const [currentId, setCurrentId] = useState("");
  const [loadingBrowsers, setLoadingBrowsers] = useState(false);

  useEffect(() => {
    if (!open) return;
    setLoadingBrowsers(true);
    api<{ current: string; browsers: BrowserEntry[] }>("/auth/browsers")
      .then((res) => {
        setCurrentId(res.current ?? "");
        setBrowsers(res.browsers ?? []);
      })
      .catch(() => { /* Tailscale sessions do not use localhost browser cookies */ })
      .finally(() => setLoadingBrowsers(false));
  }, [open]);

  async function revokeBrowser(id: string) {
    try {
      await api(`/auth/browsers/${id}`, { method: "DELETE" });
      if (id === currentId) {
        setAuthState("unauthenticated");
        setOpen(false);
        return;
      }
      setBrowsers((prev) => prev.filter((b) => b.id !== id));
      toast("브라우저 연결을 해제했습니다", "info");
    } catch (err) {
      toast("연결 해제 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  async function logoutSelf() {
    try {
      await api("/auth/logout", { method: "POST" });
      setAuthState("unauthenticated");
      setOpen(false);
    } catch (err) {
      toast("로그아웃 실패", "error", err instanceof ApiError ? err.message : undefined);
    }
  }

  const themeOptions: { id: ThemeMode; label: string; icon: React.ReactNode }[] = [
    { id: "system", label: t("settings.theme.system"), icon: <Monitor size={13} /> },
    { id: "dark", label: t("settings.theme.dark"), icon: <Moon size={13} /> },
    { id: "light", label: t("settings.theme.light"), icon: <Sun size={13} /> },
    { id: "high-contrast", label: t("settings.theme.highContrast"), icon: <Contrast size={13} /> },
  ];

  const localeOptions: { id: LocalePreference; label: string }[] = [
    { id: "auto", label: t("settings.language.auto") },
    { id: "ko", label: t("settings.language.ko") },
    { id: "en", label: t("settings.language.en") },
  ];

  return (
    <Modal open={open} onOpenChange={setOpen} title={t("settings.title")} className="max-w-md">
      <div className="space-y-5">
        {updatesFirst && <UpdateSection />}
        <div className="space-y-2">
          <Entry icon={<Server size={15} className="text-accent" />} title={t("settings.providers.title")} detail={t("settings.providers.detail")} onOpen={() => openProviders()} />
          <Entry
            icon={<UserCog size={15} className="text-accent" />}
            title={t("settings.presets.title")}
            detail={t("settings.presets.detail")}
            onOpen={() => {
              setOpen(false);
              setPresetsDialog({});
            }}
          />
        </div>

        {features.includes(GITHUB_HOSTS) && <GitHubServers />}

        {/* Display Language */}
        <div className="space-y-2">
          <div className="flex items-center gap-1.5 text-[12px] font-semibold text-dim">
            <Globe size={13} /> {t("settings.language.title")}
          </div>
          <div className="grid grid-cols-3 gap-1.5">
            {localeOptions.map((opt) => (
              <button
                key={opt.id}
                type="button"
                aria-pressed={localePref === opt.id}
                onClick={() => setLocale(opt.id)}
                className={cn(
                  "flex items-center justify-center gap-1 h-8 px-2 rounded-md text-[12px] font-medium border transition-colors cursor-pointer truncate",
                  localePref === opt.id
                    ? "bg-accent/15 text-accent border-accent/45"
                    : "bg-panel2 text-dim border-border hover:text-text",
                )}
              >
                <span>{opt.label}</span>
              </button>
            ))}
          </div>
          <p className="text-[12px] text-faint">{t("settings.language.hint")}</p>
        </div>

        {/* Theme */}
        <div className="space-y-2">
          <div className="text-[12px] font-semibold text-dim">{t("settings.theme.title")}</div>
          <div className="grid grid-cols-2 gap-1.5">
            {themeOptions.map((opt) => (
              <button
                key={opt.id}
                type="button"
                onClick={() => setTheme(opt.id)}
                className={cn(
                  "flex items-center justify-center gap-1.5 h-8 rounded-md text-[12.5px] font-medium border transition-colors cursor-pointer",
                  theme === opt.id
                    ? "bg-accent/15 text-accent border-accent/45"
                    : "bg-panel2 text-dim border-border hover:text-text",
                )}
              >
                {opt.icon}
                <span>{opt.label}</span>
              </button>
            ))}
          </div>
        </div>

        {/* CPU Rendering Saver Mode */}
        <div className="p-3 rounded-lg bg-panel2/70 border border-border space-y-3">
          <div className="flex items-center gap-1.5 text-[12px] font-semibold text-accent">
            <Cpu size={13} /> {t("settings.perf.title")}
          </div>
          <Switch
            checked={reducedMotion}
            onChange={setReducedMotion}
            label={t("settings.perf.cpuLabel")}
            description={t("settings.perf.cpuDesc")}
          />
          <div className="pt-2 border-t border-border/70">
            <div className="flex items-center gap-1.5 text-[12px] font-semibold text-dim mb-2">
              <LayoutGrid size={13} /> {t("settings.richUI.title")}
            </div>
            <Switch
              checked={guide.enabled}
              disabled={!guide.ready || guide.busy}
              onChange={(next) => void guide.set(next)}
              label={t("settings.richUI.label")}
              description={t("settings.richUI.desc")}
            />
            <div className="mt-1 flex flex-wrap items-center gap-2 text-[12px] text-dim">
              {!guide.supported ? "현재 Daemon이 지원하지 않는 설정입니다." :
                guide.failed ? <><span role="alert">현재 설정을 확인하지 못했습니다.</span><Button size="xs" disabled={guide.busy} onClick={guide.retry}>다시 확인</Button></> :
                guide.busy ? "가이드 상태 확인 중…" : "현재 Daemon에 적용됩니다. 재시작하면 기본값으로 돌아갑니다."}
            </div>
          </div>
          <div className="pt-2 border-t border-border/70">
            <div className="flex items-center gap-1.5 text-[12px] font-semibold text-dim mb-2">
              <Bell size={13} /> {t("settings.notify.title")}
            </div>
            <Switch
              checked={desktopNotifications}
              onChange={(v) => void toggleNotifications(v)}
              label={t("settings.notify.label")}
              description={t("settings.notify.desc")}
            />
          </div>
        </div>

        {/* Web Push to this device (Daemon feature push-v1) */}
        <PushSection />

        {/* Mobile / Secondary Browser Local SVG QR Pairing */}
        <QrPairSection />

        {/* In-App Updater & Drain Control */}
        {!updatesFirst && <UpdateSection />}

        {/* External Editor Launch */}
        <div className="space-y-2">
          <div className="flex items-center gap-1.5 text-[12px] font-semibold text-dim">
            <Code2 size={13} /> {t("settings.externalEditor.title")}
          </div>
          <div className="grid grid-cols-2 sm:grid-cols-4 gap-1.5">
            {EXTERNAL_EDITOR_OPTIONS.map((opt) => (
              <button
                key={opt.id}
                type="button"
                onClick={() => setExternalEditor(opt.id as ExternalEditorPreset)}
                className={cn(
                  "h-8 px-2 rounded-md text-[12px] font-medium border transition-colors cursor-pointer",
                  externalEditor === opt.id
                    ? "bg-accent/15 text-accent border-accent/45"
                    : "bg-panel2 text-dim border-border hover:text-text",
                )}
              >
                {opt.label}
              </button>
            ))}
          </div>
          {externalEditor === "custom" ? (
            <div className="space-y-1">
              <Input
                aria-label="사용자 지정 외부 에디터 URI 템플릿"
                value={externalEditorTemplate}
                onChange={(e) => setExternalEditorTemplate(e.target.value)}
                placeholder="예: subl://open?url=file://{path}&line={line}"
                className="h-8 text-[12px] font-mono"
              />
              <div className="text-[12px] text-faint">
                사용 가능한 자리 표시자: <code>{"{path}"}</code>, <code>{"{line}"}</code>, <code>{"{col}"}</code>
              </div>
            </div>
          ) : (
            <div className="text-[12px] text-faint">
              파일 패널 헤더와 컨텍스트 메뉴에서 한 번의 클릭으로 현재 파일과 줄 번호를 로컬 에디터로 엽니다.
            </div>
          )}
        </div>

        {/* Shortcuts */}
        <div className="space-y-2">
          <div className="flex items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 text-[12px] font-semibold text-dim">
              <Keyboard size={13} /> {t("settings.shortcuts.title")}
            </div>
            <Button
              size="xs"
              variant="ghost"
              onClick={() => {
                setOpen(false);
                setShortcutsOpen(true);
              }}
            >
              {t("settings.shortcuts.openCheatSheet")}
            </Button>
          </div>
          <div className="rounded-lg bg-panel2/60 border border-border divide-y divide-border text-[12px]">
            {[
              ["명령 팔레트 열기", shortcutLabel("K")],
              [PANE_TERMS.toggleLeftSidebar, shortcutLabel("B")],
              [PANE_TERMS.toggleRightTools, shortcutLabel("J")],
              [PANE_TERMS.toggleSplit, shortcutLabel("\\")],
              ["대화 내 검색", shortcutLabel("F")],
              ["편집 중인 파일 저장", shortcutLabel("S")],
            ].map(([label, keys]) => (
              <div key={label} className="flex items-center justify-between px-3 py-1.5">
                <span className="text-dim">{label}</span>
                <Kbd>{keys}</Kbd>
              </div>
            ))}
          </div>
        </div>

        {/* Connected Browsers */}
        {(loadingBrowsers || browsers.length > 0) && (
          <div className="space-y-2">
            <div className="flex items-center justify-between">
              <span className="flex items-center gap-1.5 text-[12px] font-semibold text-dim">
                <Laptop size={13} /> 로컬 브라우저 연결
              </span>
              {currentId && (
                <Button size="xs" variant="ghost" onClick={logoutSelf}>
                  <LogOut size={12} /> 로그아웃
                </Button>
              )}
            </div>
            <div className="rounded-lg border border-border divide-y divide-border bg-panel2/40">
              {browsers.map((b) => (
                <div key={b.id} className="flex items-center justify-between gap-2 px-3 py-2 text-[12px]">
                  <div className="min-w-0">
                    <div className="font-medium text-text truncate">
                      {b.name} {b.id === currentId && <span className="text-accent text-[12px]">(현재)</span>}
                    </div>
                  </div>
                  <button
                    type="button"
                    onClick={() => void revokeBrowser(b.id)}
                    title="연결 해제"
                    className="p-1 rounded text-dim hover:text-danger hover:bg-danger/10 cursor-pointer"
                  >
                    <Trash2 size={13} />
                  </button>
                </div>
              ))}
            </div>
          </div>
        )}
      </div>
    </Modal>
  );
}

/** A row that opens a screen of its own. */
function Entry({ icon, title, detail, onOpen }: { icon: React.ReactNode; title: string; detail: string; onOpen: () => void }) {
  return (
    <button
      type="button"
      onClick={onOpen}
      className="w-full flex items-center justify-between gap-3 px-3 py-2.5 rounded-lg bg-panel2 border border-border hover:border-border2 text-left cursor-pointer transition-colors"
    >
      <span className="flex items-center gap-2.5">
        {icon}
        <span>
          <span className="block text-[13px] font-semibold text-text">{title}</span>
          <span className="block text-[12px] text-dim">{detail}</span>
        </span>
      </span>
      <ChevronRight size={15} className="text-dim" />
    </button>
  );
}
