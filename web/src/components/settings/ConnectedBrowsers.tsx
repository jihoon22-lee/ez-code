// The browsers that connected with a code (internal/ade/browser_sessions.go).
import { useState } from "react";
import { api, ApiError } from "../../lib/api";
import { useRead } from "../../lib/use-read";
import { useT } from "../../lib/use-t";
import { useAppStore } from "../../store/app-store";
import { toast } from "../../store/toast-store";
import { Badge, Button } from "../../ui/primitives";
import { Group, Row, UnreadRow } from "./SettingsFrame";

interface Browser {
  id: string;
  name: string;
}

export function ConnectedBrowsers() {
  const { t } = useT();
  const { data, error, loading, again } = useRead("/auth/browsers", 0, (signal) =>
    api<{ current?: string; browsers?: Browser[] }>("/auth/browsers", { signal }));
  const [busy, setBusy] = useState("");
  const current = data?.current ?? "";
  const browsers = data?.browsers ?? [];

  /** This browser has to connect again afterwards: the address stays, so it comes back here. */
  async function end(id: string, own: () => Promise<unknown>, failed: string) {
    if (busy) return;
    setBusy(id);
    try {
      await own();
      if (id === current) return useAppStore.getState().setAuthState("unauthenticated");
      toast("브라우저 연결을 해제했습니다", "info");
      again();
    } catch (err) {
      toast(failed, "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      setBusy("");
    }
  }

  return (
    <Group
      title={t("settings.browsers.title")}
      holds={t("settings.holds.all")}
      action={current && (
        <Button size="24" className="touch-hit" disabled={busy !== ""} onClick={() => void end(current, () => api("/auth/logout", { method: "POST" }), "로그아웃 실패")}>
          {t("settings.browsers.logout")}
        </Button>
      )}
      note={data && !current ? t("settings.browsers.noCode") : undefined}
    >
      {error && !data ? (
        <UnreadRow text={t("settings.browsers.unread")} busy={loading} onRetry={again} />
      ) : !data ? (
        <Row detail={t("settings.reading")} />
      ) : browsers.length === 0 ? (
        <Row detail={t("settings.browsers.none")} />
      ) : (
        <ul className="divide-y divide-border">
          {browsers.map((b) => (
            <li key={b.id} className="flex items-center gap-3 px-3.5 py-2.5">
              <span className="min-w-0 flex-1 text-13 text-text [overflow-wrap:anywhere]">{b.name}</span>
              {b.id === current ? (
                <Badge>{t("settings.browsers.current")}</Badge>
              ) : (
                <Button
                  size="24"
                  className="touch-hit"
                  aria-label={t("settings.browsers.end.aria", { name: b.name })}
                  disabled={busy !== ""}
                  onClick={() => void end(b.id, () => api(`/auth/browsers/${encodeURIComponent(b.id)}`, { method: "DELETE" }), "연결 해제 실패")}
                >
                  {t("settings.browsers.end")}
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
    </Group>
  );
}
