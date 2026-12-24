import { useEffect, useState } from "react";
import { Bell, ChevronRight, Cpu, Keyboard, Laptop, LayoutGrid, LogOut, Monitor, Moon, Server, Sun, Trash2, UserCog } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI, type ThemeMode } from "../../store/ui-store";
import { Modal } from "../../ui/dialog";
import { Button, Kbd, Switch } from "../../ui/primitives";
import { PANE_TERMS } from "../../lib/pane-terms";
import { shortcutLabel } from "../../lib/shortcuts";
import { PushSection } from "../settings/PushSection";

interface BrowserEntry {
  id: string;
  name: string;
  created: number;
  expires: number;
  legacy: boolean;
}

export function SettingsModal() {
  const open = useUI((s) => s.settingsOpen);
  const setOpen = useUI((s) => s.setSettingsOpen);
  const theme = useUI((s) => s.theme);
  const setTheme = useUI((s) => s.setTheme);
  const reducedMotion = useUI((s) => s.reducedMotion);
  const setReducedMotion = useUI((s) => s.setReducedMotion);
  const desktopNotifications = useUI((s) => s.desktopNotifications);
  const setDesktopNotifications = useUI((s) => s.setDesktopNotifications);
  const richUIGuide = useUI((s) => s.richUIGuide);
  const setRichUIGuide = useUI((s) => s.setRichUIGuide);
  const features = useAppStore((s) => s.features);
  const openProviders = useUI((s) => s.openProviders);
  const setPresetsDialog = useUI((s) => s.setPresetsDialog);

  function toggleRichUIGuide(next: boolean) {
    setRichUIGuide(next);
    if (features.includes("a2ui-rich-v2")) {
      void api("/api/ui-guide", { method: "PUT", body: { enabled: next } }).catch(() => undefined);
    }
  }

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
    { id: "system", label: "시스템", icon: <Monitor size={13} /> },
    { id: "dark", label: "다크", icon: <Moon size={13} /> },
    { id: "light", label: "라이트", icon: <Sun size={13} /> },
  ];

  return (
    <Modal open={open} onOpenChange={setOpen} title="설정" className="max-w-md">
      <div className="space-y-5">
        <div className="space-y-2">
          <Entry icon={<Server size={15} className="text-accent" />} title="Provider 관리" detail="에이전트 CLI 등록, 시작/재시작, 진단 로그" onOpen={openProviders} />
          <Entry
            icon={<UserCog size={15} className="text-accent" />}
            title="역할 프리셋"
            detail="Provider, 모델, 에이전트와 지침을 묶어 이름 붙이기"
            onOpen={() => {
              setOpen(false);
              setPresetsDialog({});
            }}
          />
        </div>

        {/* Theme */}
        <div className="space-y-2">
          <div className="text-[12px] font-semibold text-dim">화면 테마</div>
          <div className="grid grid-cols-3 gap-1.5">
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
            <Cpu size={13} /> 성능 · 저사양 / CPU 렌더링
          </div>
          <Switch
            checked={reducedMotion}
            onChange={setReducedMotion}
            label="CPU 절약 모드 (애니메이션·블러·그림자 끄기)"
            description="GPU가 없는 사내 PC나 원격 환경에서 CSS 애니메이션, 전환 효과, 블러, 그림자, 터미널 커서 깜빡임과 스트리밍 중 실시간 문법 강조를 꺼서 CPU 부하를 줄입니다."
          />
          <div className="pt-2 border-t border-border/70">
            <div className="flex items-center gap-1.5 text-[12px] font-semibold text-dim mb-2">
              <LayoutGrid size={13} /> 리치 UI 가이드 (A2UI · Mermaid)
            </div>
            <Switch
              checked={richUIGuide}
              onChange={toggleRichUIGuide}
              label="채팅 응답에 A2UI 카드·차트·다이어그램 가이드 기본 사용"
              description="에이전트가 표·비교·계획·리뷰·차트를 리치 UI로 그리도록 안내합니다. 각 세션 입력창의 A2UI 버튼에서 개별적으로 켜고 끌 수 있습니다."
            />
          </div>
          <div className="pt-2 border-t border-border/70">
            <div className="flex items-center gap-1.5 text-[12px] font-semibold text-dim mb-2">
              <Bell size={13} /> 데스크톱 알림
            </div>
            <Switch
              checked={desktopNotifications}
              onChange={(v) => void toggleNotifications(v)}
              label="작업 완료 및 승인 요청 브라우저 알림"
              description="다른 탭을 보고 있을 때 에이전트 실행 완료 또는 승인·질문 요청이 도착하면 알림을 표시합니다."
            />
          </div>
        </div>

        {/* Web Push to this device (Daemon feature push-v1) */}
        <PushSection />

        {/* Shortcuts */}
        <div className="space-y-2">
          <div className="flex items-center gap-1.5 text-[12px] font-semibold text-dim">
            <Keyboard size={13} /> 단축키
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
