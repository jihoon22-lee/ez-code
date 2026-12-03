import { useEffect, useState, useRef } from "react";
import { A2uiSurface } from "@a2ui/react";
import { MessageProcessor } from "@a2ui/web_core";
import { basicCatalog } from "@a2ui/web_core/catalogs/basic/v1";
import { api } from "./state";
import { statusEnvelopes } from "./catalog";
export function Surface({
  id,
  revision,
  kind = "session",
}: {
  id: string;
  revision: string;
  kind?: "session" | "project" | "overview";
}) {
  const [processor] = useState(() => new MessageProcessor([basicCatalog]));
  const [ready, setReady] = useState(false);
  const [error, setError] = useState(false);
  const initialized = useRef(false);
  useEffect(() => () => processor.dispose(), [processor]);
  useEffect(() => {
    const ctrl = new AbortController();
    const endpoint =
      kind === "overview"
        ? "/api/overview"
        : (kind === "project" ? "/api/projects/" : "/api/sessions/") +
          encodeURIComponent(id);
    const owner = kind === "project" ? "project-" + id : id;
    const path =
      endpoint + "/surface" + (initialized.current ? "?delta=1" : "");
    api<Parameters<typeof processor.processMessages>[0]>(
      path,
      undefined,
      ctrl.signal,
    )
      .then((data) => {
        processor.processMessages(
          statusEnvelopes(data, owner, initialized.current),
        );
        initialized.current = true;
        setReady(true);
        setError(false);
      })
      .catch(() => {
        if (!ctrl.signal.aborted) setError(true);
      });
    return () => ctrl.abort();
  }, [id, revision, processor, kind]);
  const surface =
    ready &&
    processor.getSurface(
      "status-" + (kind === "project" ? "project-" : "") + id,
    );
  return (
    <div
      className="surface"
      data-testid={kind === "session" ? "status-surface" : kind + "-surface"}
    >
      {error ? (
        "상태 조회 지연"
      ) : surface ? (
        <A2uiSurface surface={surface} />
      ) : (
        "연결 중"
      )}
    </div>
  );
}
