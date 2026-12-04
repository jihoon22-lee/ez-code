import { useEffect, useState, useRef } from "react";
import { A2uiSurface } from "@a2ui/react";
import { MessageProcessor } from "@a2ui/web_core";
import { basicCatalog } from "@a2ui/web_core/catalogs/basic/v1";
import { api } from "./state";
import { statusEnvelopes } from "./catalog";
type StatusProps = { id:string; revision:string; kind?:"session"|"project"|"overview" };
export function Surface(props:StatusProps) {
  return <StatusSurface key={JSON.stringify([props.kind,props.id])} {...props}/>;
}
function StatusSurface({id,revision,kind="session"}:StatusProps) {
  const [processor] = useState(() => new MessageProcessor([basicCatalog]));
  const [ready, setReady] = useState(false);
  const [error, setError] = useState(false);
  const schedule = useRef<() => void>(() => {});
  useEffect(() => {
    const ctrl = new AbortController();
    const endpoint = kind==="overview"?"/api/overview":(kind==="project"?"/api/projects/":"/api/sessions/")+encodeURIComponent(id);
    const owner = kind==="project"?"project-"+id:id;
    let initialized=false, busy=false, dirty=false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function refresh() {
      timer=undefined;
      if(ctrl.signal.aborted || busy)return;
      busy=true;dirty=false;
      try {
        const messages=await api<Parameters<typeof processor.processMessages>[0]>(endpoint+"/surface"+(initialized?"?delta=1":""),undefined,ctrl.signal);
        if(ctrl.signal.aborted)return;
        processor.processMessages(statusEnvelopes(messages,owner,initialized));
        initialized=true;setReady(true);setError(false);
      } catch {if(!ctrl.signal.aborted)setError(true);}
      finally {busy=false;if(dirty && !ctrl.signal.aborted)schedule.current();}
    }
    schedule.current=()=>{
      dirty=true;
      if(!busy && timer===undefined)timer=setTimeout(refresh,initialized?60:0);
    };
    return ()=>{ctrl.abort();clearTimeout(timer);schedule.current=()=>{};processor.dispose();};
  },[processor,kind,id]);
  useEffect(()=>schedule.current(),[revision]);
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
