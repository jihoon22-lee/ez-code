import { useState } from "react";
import { api, ApiError } from "../../lib/api";
import { treatAsChoices, versionWith } from "../../lib/provider-distribution";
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
    treatAs: target?.distribution?.treatAs ?? "",
  };
}

function Fields({ target, onClose }: { target: Provider | null; onClose: () => void }) {
  const hasPaths = useAppStore((s) => ["provider-paths-v1", "session-storage-v1", "session-store-requests-v1"].every((f) => s.features.includes(f)));
  const providers = useAppStore((s) => s.providers);
  const [form, setForm] = useState(() => initial(target));
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const set = (change: Partial<typeof form>) => setForm((f) => ({ ...f, ...change }));

  const protocol = protocolOf(form.protocol);
  const openCode = protocol.id === "v2";
  const pins = openCode ? treatAsChoices(target, providers) : [];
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
            // Sent only when the form offered it (a Daemon before v0.9.0 does not).
            ...(pins.length > 0 ? { treatAs: form.treatAs } : {}),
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
            ...(pins.length > 0 && form.treatAs ? { treatAs: form.treatAs } : {}),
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
                onChange={(e) => set({ protocol: e.target.value, env: {}, profile: "", treatAs: "" })}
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
      {pins.length > 0 && (
        <div className="space-y-1">
          <Field label="고정 버전과 같게 취급">
            <Select id="provider-treat-as" value={form.treatAs} onChange={(e) => set({ treatAs: e.target.value })} className="w-full">
              <option value="">취급하지 않음</option>
              {pins.map((pin) => (
                <option key={pin} value={pin}>OpenCode {versionWith(pin)} 같게</option>
              ))}
            </Select>
          </Field>
          <p className="text-[12px] text-faint">
            공식 배포 파일이 아닌 실행 파일(직접 빌드, 확인하지 않은 버전)에서 대화 압축과 백그라운드 전환을 켭니다. 시작할 때 이 Provider의 API를 고른 버전과 비교해, 빠진 것이 없을 때만 적용합니다. 읽기 전용 리뷰는 공식 파일에서만 켜집니다.
          </p>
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
