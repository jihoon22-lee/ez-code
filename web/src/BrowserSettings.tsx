import { useEffect, useState } from "react";
import { ChevronRight, Monitor } from "lucide-react";
import { api } from "./state";

type BrowserRecord = {
  id: string;
  name: string;
  created: number;
  expires: number;
  legacy: boolean;
};
type BrowserList = { current: string; browsers: BrowserRecord[] };

export function BrowserSettings() {
  const [open, setOpen] = useState(false);
  const [list, setList] = useState<BrowserList>();
  const [error, setError] = useState("");
  const [confirm, setConfirm] = useState("");
  const [pending, setPending] = useState(false);
  const [revision, refresh] = useState(0);
  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    setError("");
    void api<BrowserList>("/auth/browsers", undefined, controller.signal)
      .then((result) => {
        if (!controller.signal.aborted) setList(result);
      })
      .catch((e) => {
        if (!controller.signal.aborted) setError(String(e));
      });
    return () => controller.abort();
  }, [open, revision]);

  async function revoke(id: string) {
    if (!list || pending) return;
    setPending(true);
    try {
      const own = id === list.current;
      if (own) await api("/auth/logout", {});
      else
        await api(
          "/auth/browsers/" + encodeURIComponent(id),
          undefined,
          undefined,
          "DELETE",
        );
      if (own) {
        location.reload();
        return;
      }
      setConfirm("");
      refresh((n) => n + 1);
    } catch (e) {
      setError(String(e));
    } finally {
      setPending(false);
    }
  }
  return (
    <>
      <button
        type="button"
        className="settings-option"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        <Monitor size={16} /> 로컬 브라우저 연결 <ChevronRight size={15} />
      </button>
      {open && (
        <section
          aria-label="로컬 브라우저 연결"
          className="grid max-h-[50dvh] gap-2 overflow-auto"
        >
          {error && (
            <p role="alert">
              {error}{" "}
              <button type="button" onClick={() => refresh((n) => n + 1)}>
                다시 읽기
              </button>
            </p>
          )}
          {!list && !error && <p role="status">연결 목록을 읽는 중…</p>}
          {list?.browsers.length === 0 && (
            <p>페어링한 로컬 브라우저가 없습니다.</p>
          )}
          {list?.browsers.map((item) => (
            <div
              key={item.id}
              className="grid gap-1 border-b border-[var(--line)] py-2"
            >
              <strong>
                {item.name}
                {item.id === list.current && " · 현재 브라우저"}
              </strong>
              <span>
                연결 {new Date(item.created * 1000).toLocaleString("ko-KR")} ·
                만료 {new Date(item.expires * 1000).toLocaleDateString("ko-KR")}
              </span>
              {confirm === item.id ? (
                <div>
                  <p>
                    {item.legacy
                      ? "이전 버전의 연결을 공유하는 모든 브라우저가 로그아웃됩니다."
                      : "이 브라우저의 접속과 열린 스트림이 종료됩니다."}
                  </p>
                  <button
                    type="button"
                    disabled={pending}
                    onClick={() => void revoke(item.id)}
                  >
                    해제 확인
                  </button>
                  <button
                    type="button"
                    disabled={pending}
                    onClick={() => setConfirm("")}
                  >
                    취소
                  </button>
                </div>
              ) : (
                <button
                  type="button"
                  disabled={pending}
                  onClick={() => setConfirm(item.id)}
                >
                  {item.id === list.current ? "로그아웃" : "연결 해제"}
                </button>
              )}
            </div>
          ))}
        </section>
      )}
    </>
  );
}
