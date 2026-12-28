import { useState } from "react";
import { api, ApiError } from "../../lib/api";
import { needsSecurityTrustOptIn } from "../../lib/provider-distribution";
import { PROJECT_GRANTS_FEATURE } from "../../lib/project-boundary";
import { argumentLines, protocolOf, providerProtocols } from "../../lib/provider-protocols";
import type { Provider } from "../../lib/types";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { Modal } from "../../ui/dialog";
import { Field, FormError, TextArea } from "../../ui/form";
import { Button, Input, Select, Switch } from "../../ui/primitives";
import { ProviderPaths, providerPathKeys } from "./ProviderPaths";

export const TODO_TOOL = "에이전트가 할 일 목록을 만들어, 세션마다 3/7처럼 진행 단계가 보입니다.";

/** Registers a Provider, or changes what one was registered with (`target`). */
export function ProviderForm({ open, target, onClose }: { open: boolean; target: Provider | null; onClose: () => void }) {
  return (
    <Modal
      open={open}
      onOpenChange={(next) => { if (!next) onClose(); }}
      title={target ? `${target.name} 설정 편집` : "Provider 추가"}
      description="CLI의 실행 파일과 사용할 프로필을 지정하세요."
    >
      <Fields target={target} onClose={onClose} />
    </Modal>
  );
}

function initial(target: Provider | null) {
  return {
    id: target?.id ?? "",
    name: target?.name ?? "",
    protocol: target?.protocol || "v2",
    management: target?.management || "external",
    profile: target?.profile ?? "",
    executable: target?.executable ?? "",
    args: (target?.args ?? []).join("\n"),
    nativeConfig: target?.nativeConfig ?? "",
    env: target?.env ?? {},
    allowEnv: (target?.allowEnv ?? []).join(", "),
    startupPolicy: target?.startupPolicy || "auto",
    inheritPath: target?.inheritPath ?? true,
    enableProjectConfig: target?.enableProjectConfig ?? true,
    todoTool: true,
    boundaryPlugin: target?.boundaryPlugin ?? false,
    trustSecurityBoundaries: target?.trustSecurityBoundaries ?? false,
  };
}

function Fields({ target, onClose }: { target: Provider | null; onClose: () => void }) {
  const hasPaths = useAppStore((s) => ["provider-paths-v1", "session-storage-v1", "session-store-requests-v1"].every((f) => s.features.includes(f)));
  const [form, setForm] = useState(() => initial(target));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const set = (change: Partial<typeof form>) => setForm((f) => ({ ...f, ...change }));

  const protocol = protocolOf(form.protocol);
  const openCode = protocol.id === "v2";
  const grantSupport = useAppStore((s) => s.features.includes(PROJECT_GRANTS_FEATURE));
  const boundaryOnly = grantSupport && openCode && target?.pluginPolicy === "disabled";
  const showSecurityTrust = needsSecurityTrustOptIn(protocol.id, target);
  const paths = hasPaths && providerPathKeys(protocol.id).length > 0;
  const management = protocol.sharedOnly ? "external" : form.management;

  async function save(e: React.FormEvent) {
    e.preventDefault();
    setSaving(true);
    setError("");
    const both = {
      name: form.name.trim(),
      executable: form.executable.trim(),
      ...(protocol.takesArguments ? { args: argumentLines(form.args) } : {}),
      ...(paths ? { env: form.env } : {}),
      allowEnv: form.allowEnv.split(/[,\s]+/).filter(Boolean),
      startupPolicy: form.startupPolicy,
      inheritPath: form.inheritPath,
      ...(protocol.sharedOnly ? {} : { enableProjectConfig: form.enableProjectConfig }),
    };
    try {
      if (target) {
        await api(`/api/providers/${encodeURIComponent(target.id)}`, {
          method: "PATCH",
          body: {
            ...both,
            nativeConfig: form.nativeConfig.trim(),
            ...(boundaryOnly ? { boundaryPlugin: form.boundaryPlugin } : {}),
            ...(showSecurityTrust ? { trustSecurityBoundaries: form.trustSecurityBoundaries } : {}),
          },
        });
        toast("Provider 설정을 저장했습니다. 재시작하면 적용됩니다.", "success");
      } else {
        const created = await api<{ lifecycle: string; error?: string }>("/api/providers", {
          method: "POST",
          body: {
            ...both,
            id: form.id.trim(),
            protocol: protocol.id,
            management,
            ...(form.profile.trim() ? { profile: form.profile.trim() } : {}),
            ...(openCode && form.nativeConfig.trim() ? { nativeConfig: form.nativeConfig.trim() } : {}),
            ...(openCode ? { todoTool: form.todoTool } : {}),
            ...(showSecurityTrust && form.trustSecurityBoundaries ? { trustSecurityBoundaries: true } : {}),
            startNow: true,
          },
        });
        if (created?.lifecycle === "failed") toast("Provider를 등록했지만 시작하지 못했습니다.", "error", created.error);
        else toast("Provider를 등록했습니다", "success");
      }
      onClose();
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "저장하지 못했습니다. 잠시 뒤 다시 시도하세요.");
    } finally {
      setSaving(false);
    }
  }

  return (
    <form onSubmit={save} className="space-y-3">
      {!target && (
        <>
          <div className="grid grid-cols-2 gap-2.5">
            <Field label="에이전트">
              <Select
                id="provider-protocol"
                value={protocol.id}
                // What is typed about one CLI's profile means nothing to another.
                onChange={(e) => set({ protocol: e.target.value, env: {}, profile: "", trustSecurityBoundaries: false })}
                className="w-full"
              >
                {providerProtocols.map((p) => <option key={p.id} value={p.id}>{p.label}</option>)}
              </Select>
            </Field>
            {!protocol.sharedOnly && (
              <Field label="프로필 방식">
                <Select id="provider-management" value={form.management} onChange={(e) => set({ management: e.target.value })} className="w-full">
                  <option value="external">기존 사용자 프로필 공유</option>
                  <option value="managed">격리 프로필 새로 생성</option>
                </Select>
              </Field>
            )}
          </div>
          {protocol.note && <p className="text-[12px] text-dim leading-relaxed">{protocol.note}</p>}
          <Field label="Provider ID">
            <Input value={form.id} onChange={(e) => set({ id: e.target.value })} placeholder={`예: ${protocol.example.id}`} required />
          </Field>
        </>
      )}
      <Field label="표시 이름">
        <Input value={form.name} onChange={(e) => set({ name: e.target.value })} placeholder={`예: ${protocol.example.name}`} />
      </Field>
      <Field label="실행 파일 절대 경로">
        <Input value={form.executable} onChange={(e) => set({ executable: e.target.value })} placeholder={protocol.example.executable} className="font-mono" required />
      </Field>
      {protocol.takesArguments && (
        <div className="space-y-1">
          <Field label="실행 인자 (한 줄에 하나)">
            <TextArea rows={2} spellCheck={false} value={form.args} onChange={(e) => set({ args: e.target.value })} placeholder="--acp" className="font-mono" />
          </Field>
          <p className="text-[12px] text-faint">CLI를 ACP 모드로 시작하는 인자입니다. CLI의 도움말에서 확인하세요. 셸을 거치지 않으므로 따옴표 없이 입력합니다.</p>
        </div>
      )}
      {!target && protocol.profile && (
        <Field label="에이전트 프로필 경로 (선택)">
          <Input
            value={form.profile}
            onChange={(e) => set({ profile: e.target.value })}
            placeholder={form.management === "external" ? `비우면 ${protocol.profile} 사용` : "비우면 ez-code 격리 프로필 자동 생성"}
            className="font-mono"
          />
        </Field>
      )}
      {openCode && (
        <div className="space-y-1">
          <Field label="설정 파일 (opencode.json) 경로 (선택)">
            <Input value={form.nativeConfig} onChange={(e) => set({ nativeConfig: e.target.value })} placeholder="/opt/team/config/opencode.json" className="font-mono" />
          </Field>
          <p className="text-[12px] text-faint">
            .json 또는 .jsonc 파일의 절대 경로, 또는 이 Provider 프로필의 config 폴더 안에 있는 파일 이름을 입력합니다.
          </p>
        </div>
      )}
      {paths && (
        <ProviderPaths
          input={{ id: form.id.trim(), protocol: protocol.id, management, profile: form.profile.trim(), executable: form.executable.trim(), env: form.env }}
          onChange={(env) => set({ env })}
        />
      )}
      <div className="grid grid-cols-2 gap-2.5">
        <Field label="허용 환경변수 (쉼표 구분)">
          <Input value={form.allowEnv} onChange={(e) => set({ allowEnv: e.target.value })} placeholder="HTTPS_PROXY, TEAM_API_KEY" className="font-mono" />
        </Field>
        <Field label="시작 정책">
          <Select value={form.startupPolicy} onChange={(e) => set({ startupPolicy: e.target.value })} className="w-full">
            <option value="auto">자동 시작</option>
            <option value="manual">수동 시작</option>
          </Select>
        </Field>
      </div>
      {boundaryOnly && (
        <Switch
          checked={form.boundaryPlugin}
          onChange={(boundaryPlugin) => set({ boundaryPlugin })}
          label="프로젝트 경계 검사만 켜기"
          description="등록된 폴더가 겹칠 때 실제 경로로 구분하고 프로젝트 간 허용을 기억합니다. 다른 ez-code 도구는 꺼진 상태로 유지됩니다. Provider를 재시작하면 적용됩니다."
        />
      )}
      {showSecurityTrust && (
        <div className="space-y-1.5 rounded-lg border border-border bg-panel2/40 p-2.5">
          <Switch
            checked={form.trustSecurityBoundaries}
            onChange={(trustSecurityBoundaries) => set({ trustSecurityBoundaries })}
            label="보안 경계 기능 신뢰 (읽기 전용 리뷰 · 프로젝트 경계)"
            description="공식 검증 파일이 아닌 OpenCode에서도 권한 API 계약이 확인되면 읽기 전용 Git 리뷰와 프로젝트 경계 확인을 켭니다. 같은 지원 메이저 내 업데이트에서는 유지되며, 메이저가 바뀌거나 권한 계약이 맞지 않으면 자동으로 해제됩니다."
          />
          {target?.compatibility?.trustRevoked && target.compatibility.trustRevokedReason && (
            <p role="alert" className="text-[12px] text-warning bg-warning/10 border border-warning/30 rounded-md px-2.5 py-1.5 break-words">
              {target.compatibility.trustRevokedReason}
            </p>
          )}
        </div>
      )}
      <div className="space-y-2.5 pt-1">
        <Switch
          checked={form.inheritPath}
          onChange={(inheritPath) => set({ inheritPath })}
          label="호스트 개발 도구 PATH 전달"
          description="에이전트가 go, node, pnpm, python 등 사용자 개발 도구를 실행할 수 있도록 PATH를 전달합니다."
        />
        {!protocol.sharedOnly && (
          <Switch
            checked={form.enableProjectConfig}
            onChange={(enableProjectConfig) => set({ enableProjectConfig })}
            label="프로젝트 설정 (opencode.json · MCP) 허용"
            description="각 프로젝트 루트의 opencode.json, MCP 서버, 플러그인 설정을 활성화합니다."
          />
        )}
        {!target && openCode && (
          <Switch checked={form.todoTool} onChange={(todoTool) => set({ todoTool })} label="할 일 도구" description={`${TODO_TOOL} OpenCode 설정 파일은 바꾸지 않습니다.`} />
        )}
      </div>
      <FormError>{error}</FormError>
      <div className="flex justify-end gap-2 pt-2">
        <Button variant="ghost" onClick={onClose}>취소</Button>
        <Button type="submit" variant="primary" disabled={saving}>
          {saving ? "저장 중…" : target ? "저장" : "등록 및 시작"}
        </Button>
      </div>
    </form>
  );
}
