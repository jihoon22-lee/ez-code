import { useEffect, useState, useRef } from "react";
import { A2uiSurface } from "@a2ui/react";
import { MessageProcessor } from "@a2ui/web_core";
import { basicCatalog } from "@a2ui/web_core/catalogs/basic/v1";
import { api } from "./state";
import { statusEnvelopes } from "./catalog";
export function Surface({ id, revision }: { id: string; revision: string }) {
  const [processor] = useState(() => new MessageProcessor([basicCatalog]));
  const [ready, setReady] = useState(false);
  const [error, setError] = useState(false);
  const initialized = useRef(false);
  useEffect(() => () => processor.dispose(), [processor]);
  useEffect(() => {
    const ctrl = new AbortController();
    const path =
      "/api/sessions/" +
      encodeURIComponent(id) +
      "/surface" +
      (initialized.current ? "?delta=1" : "");
    api<Parameters<typeof processor.processMessages>[0]>(
      path,
      undefined,
      ctrl.signal,
    )
      .then((data) => {
        processor.processMessages(
          statusEnvelopes(data, id, initialized.current),
        );
        initialized.current = true;
        setReady(true);
        setError(false);
      })
      .catch(() => {
        if (!ctrl.signal.aborted) setError(true);
      });
    return () => ctrl.abort();
  }, [id, revision, processor]);
  const surface = ready && processor.getSurface("status-" + id);
  return (
    <div className="surface" data-testid="status-surface">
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
