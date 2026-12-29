import { useCallback, useEffect, useState } from "react";
import { ArrowRight, CheckCircle2, FolderGit2, RefreshCw, Rocket, Server, Sparkles } from "lucide-react";
import { hasProjectTrust, registrationRequest, wideRefusal, WIDE_CONFIRM_LABEL } from "../../lib/project-trust";
import { TrustAnswerField, WideNotice } from "../ProjectTrust";
import { api, ApiError } from "../../lib/api";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { useUI } from "../../store/ui-store";
import { Modal } from "../../ui/dialog";
import { Badge, Button, Input } from "../../ui/primitives";

interface DetectedCLI {
  kind: string;
  protocol: string;
  label: string;
  binary: string;
  found: boolean;
  path?: string;
  version?: string;
  registered: boolean;
}

interface OnboardingDetection {
  detectedCLIs: DetectedCLI[];
  suggestedProject?: { directory: string; name: string; isGit: boolean };
  needsOnboarding: boolean;
  projectsCount: number;
  runningProviders: number;
}

export function OnboardingWizard({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const [step, setStep] = useState<1 | 2 | 3>(1);
  const [data, setData] = useState<OnboardingDetection | null>(null);
  const [loading, setLoading] = useState(false);
  const [busyCLI, setBusyCLI] = useState<string | null>(null);
  const [projectDir, setProjectDir] = useState("");
  const [registeringProject, setRegisteringProject] = useState(false);
  const features = useAppStore((s) => s.features);
  const [trust, setTrust] = useState(false);
  const [wide, setWide] = useState("");
  function chooseDirectory(path: string) {
    setProjectDir(path);
    setTrust(false);
    setWide("");
  }

  const bootstrap = useAppStore((s) => s.bootstrap);
  const openProviders = useUI((s) => s.openProviders);
  const openDraftSession = useUI((s) => s.openDraftSession);

  const detect = useCallback(async () => {
    setLoading(true);
    try {
      const res = await api<OnboardingDetection>("/api/onboarding/detect");
      setData(res);
      if (res.suggestedProject?.directory) {
        setProjectDir((prev) => prev || res.suggestedProject!.directory);
      }
    } catch (err) {
      toast("환경 감지에 실패했습니다", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (open) {
      setStep(1);
      setTrust(false);
      setWide("");
      void detect();
    }
  }, [open, detect]);

  async function registerCLI(cli: DetectedCLI) {
    if (busyCLI) return;
    setBusyCLI(cli.kind);
    try {
      await api("/api/providers", {
        method: "POST",
        body: {
          id: cli.kind,
          name: cli.label,
          protocol: cli.protocol,
          command: cli.path || cli.binary,
          management: "external",
          startNow: true,
        },
      });
      await bootstrap();
      await detect();
      toast(`${cli.label} Provider를 등록했습니다`, "success");
    } catch (err) {
      toast("Provider 등록 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusyCLI(null);
    }
  }

  async function registerProject(e: React.FormEvent) {
    e.preventDefault();
    const dir = projectDir.trim();
    if (!dir || registeringProject) return;
    setRegisteringProject(true);
    try {
      const { endpoint, body } = registrationRequest("local", { directory: dir, repository: "", useGitHubLogin: false },
        { trust, confirmWide: Boolean(wide) }, features);
      await api(endpoint, { method: "POST", body });
      setTrust(false);
      setWide("");
      await bootstrap();
      await detect();
      toast("프로젝트를 등록했습니다", "success");
      setStep(3);
    } catch (err) {
      const message = wideRefusal(features, err);
      if (message) setWide(message);
      else toast("프로젝트 등록 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setRegisteringProject(false);
    }
  }

  const foundCLIs = (data?.detectedCLIs ?? []).filter((c) => c.found);
  const missingCLIs = (data?.detectedCLIs ?? []).filter((c) => !c.found);

  return (
    <Modal open={open} onOpenChange={onOpenChange} title="빠른 시작 설정" className="max-w-lg">
      <div className="space-y-4">
        {/* Step Indicator */}
        <div className="flex items-center gap-2 text-[12px]">
          {[
            [1, "1. CLI 감지"],
            [2, "2. 프로젝트 등록"],
            [3, "3. 첫 세션"],
          ].map(([n, label]) => (
            <button
              key={n}
              type="button"
              onClick={() => setStep(n as 1 | 2 | 3)}
              className={`px-2.5 py-1 rounded-md border cursor-pointer transition-colors ${
                step === n
                  ? "bg-accent/15 text-accent border-accent/45 font-medium"
                  : "bg-panel2 text-dim border-border hover:text-text"
              }`}
            >
              {label}
            </button>
          ))}
        </div>

        {step === 1 && (
          <div className="space-y-3">
            <div className="flex items-center justify-between gap-2">
              <p className="text-[12.5px] text-dim">
                이 기기에 설치된 공식 에이전트 CLI를 자동 감지합니다. 로그인 정보나 프로필 파일은 읽거나 복사하지 않습니다.
              </p>
              <Button size="xs" variant="ghost" disabled={loading} onClick={() => void detect()}>
                <RefreshCw size={12} className={loading ? "animate-spin" : ""} />
              </Button>
            </div>

            {loading && !data ? (
              <div className="p-4 text-[12px] text-faint">설치된 CLI를 찾는 중…</div>
            ) : (
              <div className="space-y-2">
                {foundCLIs.length === 0 ? (
                  <div className="p-3 rounded-lg border border-border bg-panel2/50 text-[12px] text-dim space-y-1">
                    <div>PATH에서 감지된 공식 에이전트 CLI가 없습니다.</div>
                    <div className="text-faint">
                      OpenCode, Claude Code, Codex CLI, Pi 중 하나를 설치·로그인한 뒤 새로고침하거나 Provider 관리에서 직접 경로를 지정하세요.
                    </div>
                  </div>
                ) : (
                  foundCLIs.map((cli) => (
                    <div key={cli.kind} className="flex items-center justify-between gap-2 px-3 py-2 rounded-lg border border-border bg-panel2/50">
                      <div className="min-w-0">
                        <div className="flex items-center gap-1.5 text-[12.5px] font-medium text-text">
                          <Server size={13} className="text-accent shrink-0" />
                          <span>{cli.label}</span>
                          {cli.version && <Badge>{cli.version}</Badge>}
                        </div>
                        <div className="text-[12px] font-mono text-faint truncate">{cli.path}</div>
                      </div>
                      {cli.registered ? (
                        <Badge className="text-success shrink-0">등록됨</Badge>
                      ) : (
                        <Button
                          size="xs"
                          variant="primary"
                          disabled={busyCLI !== null}
                          onClick={() => void registerCLI(cli)}
                        >
                          {busyCLI === cli.kind ? "등록 중…" : "등록하기"}
                        </Button>
                      )}
                    </div>
                  ))
                )}

                {missingCLIs.length > 0 && (
                  <div className="text-[12px] text-faint">
                    미설치: {missingCLIs.map((c) => c.label).join(", ")}
                  </div>
                )}
              </div>
            )}

            <div className="flex items-center justify-between pt-2 border-t border-border">
              <Button
                size="xs"
                variant="ghost"
                onClick={() => {
                  onOpenChange(false);
                  openProviders();
                }}
              >
                직접 Provider 설정
              </Button>
              <Button size="sm" variant="primary" onClick={() => setStep(2)}>
                다음 단계 <ArrowRight size={13} />
              </Button>
            </div>
          </div>
        )}

        {step === 2 && (
          <form onSubmit={registerProject} className="space-y-3">
            <p className="text-[12.5px] text-dim">
              작업을 진행할 로컬 Git 저장소나 폴더 경로를 등록하세요.
            </p>
            {data?.suggestedProject && (
              <div className="p-2.5 rounded-lg border border-accent/40 bg-accent/10 flex items-center justify-between gap-2 text-[12px]">
                <div className="min-w-0 flex items-center gap-2">
                  <FolderGit2 size={14} className="text-accent shrink-0" />
                  <div className="min-w-0">
                    <div className="font-medium text-text truncate">{data.suggestedProject.name}</div>
                    <div className="font-mono text-dim truncate">{data.suggestedProject.directory}</div>
                  </div>
                </div>
                <Button
                  type="button"
                  size="xs"
                  variant="secondary"
                  disabled={registeringProject}
                  onClick={() => chooseDirectory(data.suggestedProject!.directory)}
                >
                  선택
                </Button>
              </div>
            )}
            <div className="space-y-1">
              <label htmlFor="onboarding-project-dir" className="block text-[12px] font-medium text-dim">
                프로젝트 경로
              </label>
              <Input
                id="onboarding-project-dir"
                value={projectDir}
                onChange={(e) => chooseDirectory(e.target.value)}
                disabled={registeringProject}
                placeholder="/home/user/projects/my-app"
                className="font-mono text-[12.5px]"
              />
            </div>
            {hasProjectTrust(features) && <TrustAnswerField checked={trust} onChange={setTrust} disabled={registeringProject} />}
            {wide && <WideNotice sentence={wide} />}
            <div className="flex items-center justify-between pt-2 border-t border-border">
              <Button type="button" size="sm" variant="ghost" onClick={() => setStep(1)}>
                이전
              </Button>
              <div className="flex items-center gap-1.5">
                <Button type="button" size="sm" variant="ghost" onClick={() => setStep(3)}>
                  건너뛰기
                </Button>
                <Button type="submit" size="sm" variant="primary" disabled={registeringProject || !projectDir.trim()}>
                  {registeringProject ? "등록 중…" : wide ? WIDE_CONFIRM_LABEL : "프로젝트 등록"}
                </Button>
              </div>
            </div>
          </form>
        )}

        {step === 3 && (
          <div className="space-y-4">
            <div className="p-4 rounded-lg border border-success/40 bg-success/10 flex items-start gap-3">
              <CheckCircle2 size={18} className="text-success shrink-0 mt-0.5" />
              <div className="space-y-1 text-[12.5px]">
                <div className="font-semibold text-text">준비되었습니다!</div>
                <div className="text-dim">
                  프로젝트 {data?.projectsCount ?? 0}개 · 실행 중인 Provider {data?.runningProviders ?? 0}개
                </div>
                <div className="text-[12px] text-faint">
                  이제 첫 세션을 열어 코드 분석, 수정, Diff 리뷰를 바로 시작할 수 있습니다.
                </div>
              </div>
            </div>
            <div className="flex items-center justify-between pt-2 border-t border-border">
              <Button size="sm" variant="ghost" onClick={() => onOpenChange(false)}>
                닫기
              </Button>
              <Button
                size="sm"
                variant="primary"
                onClick={() => {
                  onOpenChange(false);
                  openDraftSession();
                }}
              >
                <Rocket size={13} /> 첫 세션 시작하기
              </Button>
            </div>
          </div>
        )}
      </div>
    </Modal>
  );
}

export function OnboardingBanner({ onOpen }: { onOpen: () => void }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-3 px-4 py-3 rounded-xl bg-accent/10 border border-accent/35 text-[12.5px]">
      <div className="flex items-center gap-2 text-text">
        <Sparkles size={15} className="text-accent shrink-0" />
        <span>처음이신가요? 설치된 AI CLI를 자동 감지하고 첫 프로젝트를 1분 안에 연결할 수 있습니다.</span>
      </div>
      <Button size="xs" variant="primary" onClick={onOpen}>
        빠른 시작 마법사
      </Button>
    </div>
  );
}
