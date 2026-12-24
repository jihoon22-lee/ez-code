import { useState } from "react";
import { Trash2 } from "lucide-react";
import { api, ApiError } from "../../lib/api";
import { CLAUDE_CODE, CODEX } from "../../lib/provider-protocols";
import { Button, Input, Select } from "../../ui/primitives";

const xdg = ["XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"];
const agent = "PI_CODING_AGENT_DIR";
const sessions = "PI_CODING_AGENT_SESSION_DIR";

export function providerPathKeys(protocol: string) {
  switch (protocol) {
    case "pi-rpc": return [agent, sessions, "HOME"];
    case "omp-acp": return [agent, "HOME", ...xdg];
    case CLAUDE_CODE: return ["CLAUDE_CONFIG_DIR"];
    case CODEX: return ["CODEX_HOME"];
    case "v2": return ["HOME", "XDG_CONFIG_HOME", ...xdg, "OPENCODE_DB"];
    default: return [];
  }
}

type PathInput = {
  id: string;
  protocol: string;
  executable: string;
  management: string;
  profile: string;
  env: Record<string, string>;
};

type Preview = { sessionPath: string; exists: boolean };

export function ProviderPaths({ input, onChange }: {
  input: PathInput;
  onChange: (env: Record<string, string>) => void;
}) {
  const [result, setResult] = useState<{ key: string; value?: Preview; error?: string }>();
  const [checking, setChecking] = useState(false);
  const { protocol, env } = input;
  const key = JSON.stringify(input);
  const current = result?.key === key ? result : undefined;
  const available = providerPathKeys(protocol).filter((name) => !(name in env));

  async function check() {
    setChecking(true);
    try {
      const value = await api<Preview>("/api/providers/preview", { method: "POST", body: input });
      setResult({ key, value });
    } catch (err) {
      setResult({ key, error: err instanceof ApiError ? err.message : "경로를 확인하지 못했습니다." });
    } finally {
      setChecking(false);
    }
  }

  return (
    <details className="rounded-lg border border-border bg-panel2/40 text-[12px]">
      <summary className="cursor-pointer px-3 py-2.5 font-medium text-text">
        실행 환경 변수 {Object.keys(env).length > 0 && <span className="text-accent">· {Object.keys(env).length}개</span>}
      </summary>
      <div className="px-3 pb-3 space-y-2.5">
        <p className="text-dim leading-relaxed">
          {protocol === "v2" ? "세션을 분리하려면 XDG_DATA_HOME 또는 OPENCODE_DB를 지정하세요. 기존 DB는 OPENCODE_DB로 직접 선택하세요."
            : protocol === "pi-rpc" ? "에이전트 프로필 전체 또는 세션 폴더만 따로 지정할 수 있습니다."
            : protocol === CLAUDE_CODE ? "다른 계정이나 설정으로 쓰려면 CLAUDE_CONFIG_DIR에 그 폴더를 지정하고, 터미널에서 같은 폴더로 로그인하세요."
            : protocol === CODEX ? "다른 계정이나 설정으로 쓰려면 CODEX_HOME에 그 폴더를 지정하고, 터미널에서 같은 폴더로 로그인하세요."
            : "PI_CODING_AGENT_DIR로 프로필을 분리하세요. XDG 경로는 기본 프로필에서 해당 omp 폴더가 있을 때 적용됩니다."}
          {" "}절대 경로의 <code>$USER</code>는 실행 계정명으로 바뀝니다.
        </p>
        {Object.entries(env).map(([name, value]) => (
          <div key={name} className="space-y-1">
            <label className="font-mono text-dim break-all" htmlFor={name}>{name}</label>
            <div className="flex gap-1.5">
              <Input id={name} className="min-w-0 font-mono" value={value} required
                placeholder={name === "OPENCODE_DB" ? "/data/$USER/opencode.db" : "/data/$USER/work"}
                onChange={(e) => onChange({ ...env, [name]: e.target.value })} />
              <Button variant="ghost" aria-label={name + " 삭제"} onClick={() => {
                const next = { ...env };
                delete next[name];
                onChange(next);
              }}><Trash2 size={14} /></Button>
            </div>
          </div>
        ))}
        <div className="flex flex-wrap items-center gap-2">
          {available.length > 0 && (
            <Select aria-label="경로 변수 추가" className="min-w-0 flex-1 max-w-full" value=""
              onChange={(e) => onChange({ ...env, [e.target.value]: "" })}>
              <option value="" disabled>+ 변수 추가</option>
              {available.map((name) => <option key={name} value={name}>{name}</option>)}
            </Select>
          )}
          <Button onClick={check} disabled={checking}>{checking ? "확인 중…" : "세션 경로 확인"}</Button>
        </div>
        <div aria-live="polite">
          {current?.error && <p role="alert" className="text-danger">{current.error}</p>}
          {current?.value && (
            <div className="rounded-md bg-panel border border-border p-2 space-y-1">
              <div className="text-dim">{current.value.exists ? "기존 저장소" : "새 저장소"}</div>
              <div className="font-mono text-text break-all">{current.value.sessionPath}</div>
              {protocol === "v2" && input.management === "external" && current.value.exists && !env.OPENCODE_DB &&
                <Button size="xs" onClick={() => onChange({ ...env, OPENCODE_DB: current.value!.sessionPath })}>이 DB 사용</Button>}
            </div>
          )}
        </div>
      </div>
    </details>
  );
}
