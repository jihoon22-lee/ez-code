import { useEffect, useState } from "react";
import { ChevronRight, Cpu, Keyboard, Laptop, LogOut, Monitor, Moon, Server, Sun, Trash2 } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { cn } from "../../lib/utils";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI, type ThemeMode } from "../../store/ui-store";
import { Modal } from "../../ui/dialog";
import { Button, Kbd, Switch } from "../../ui/primitives";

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
  const openProviders = useUI((s) => s.openProviders);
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
        {/* Provider Manager Entry */}
        <button
          type="button"
          onClick={openProviders}
          className="w-full flex items-center justify-between gap-3 px-3 py-2.5 rounded-lg bg-panel2 border border-border hover:border-border2 text-left cursor-pointer transition-colors"
        >
          <span className="flex items-center gap-2.5">
            <Server size={15} className="text-accent" />
            <span>
              <span className="block text-[13px] font-semibold text-text">OpenCode Provider 관리</span>
              <span className="block text-[11.5px] text-dim">바이너리·설정 등록, 시작/재시작, 진단 로그</span>
            </span>
          </span>
          <ChevronRight size={15} className="text-dim" />
        </button>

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
        <div className="p-3 rounded-lg bg-panel2/70 border border-border">
          <div className="flex items-center gap-1.5 text-[11.5px] font-semibold text-accent mb-2">
            <Cpu size={13} /> 성능 · 저사양 / CPU 렌더링
          </div>
          <Switch
            checked={reducedMotion}
            onChange={setReducedMotion}
            label="CPU 절약 모드 (애니메이션·블러 끄기)"
            description="GPU가 없는 사내 PC나 원격 환경에서 모든 CSS 애니메이션, 전환 효과, 배경 블러를 꺼서 CPU 부하를 줄입니다."
          />
        </div>

        {/* Shortcuts */}
        <div className="space-y-2">
          <div className="flex items-center gap-1.5 text-[12px] font-semibold text-dim">
            <Keyboard size={13} /> 단축키
          </div>
          <div className="rounded-lg bg-panel2/60 border border-border divide-y divide-border text-[12px]">
            {[
              ["명령 팔레트 열기", "Ctrl / ⌘ + K"],
              ["좌측 사이드바 접기/펼치기", "Ctrl / ⌘ + B"],
              ["우측 도구 패널 접기/펼치기", "Ctrl / ⌘ + J"],
              ["2분할 보기 전환", "Ctrl / ⌘ + \\"],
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
                      {b.name} {b.id === currentId && <span className="text-accent text-[11px]">(현재)</span>}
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
