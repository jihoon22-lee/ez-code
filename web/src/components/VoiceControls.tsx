import { useEffect, useRef, useState } from "react";
import { Mic, Square } from "lucide-react";
import { api, ApiError } from "../lib/api";
import type { SessionAudio, VoiceKind } from "../lib/session-audio";
import type { Session } from "../lib/types";
import { cn } from "../lib/utils";
import { toast } from "../store/toast-store";
import { Modal } from "../ui/dialog";
import { Button, Select } from "../ui/primitives";
import { BARE_ICON } from "./composer/bare-button";

const labels: Record<VoiceKind, string> = { transcription: "음성 입력", speech: "응답 읽기" };

function dispose(recorder: MediaRecorder) {
  recorder.onstop = null;
  recorder.ondataavailable = null;
  recorder.onerror = null;
  if (recorder.state !== "inactive") {
    try { recorder.stop(); } catch { /* The device may have been disconnected. */ }
  }
  recorder.stream.getTracks().forEach((track) => track.stop());
}

function audioData(blob: Blob) {
  return new Promise<string>((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result).split(",")[1] ?? "");
    reader.onerror = () => reject(new Error("오디오 파일을 읽을 수 없습니다."));
    reader.readAsDataURL(blob);
  });
}

/** The microphone, and the choice of the models that hear and speak (`settings`), which is opened from elsewhere. */
export function VoiceControls({ audio, session, onText, settings, onSettings }: {
  audio: SessionAudio;
  session: Session;
  onText: (text: string) => void;
  settings: boolean;
  onSettings: (open: boolean) => void;
}) {
  const [state, setState] = useState<"idle" | "starting" | "recording" | "transcribing">("idle");
  const active = useRef<MediaRecorder | null>(null);
  const request = useRef<AbortController | null>(null);
  const recording = state === "recording";
  const model = audio.selected.transcription;
  useEffect(() => () => {
    request.current?.abort();
    if (active.current) dispose(active.current);
  }, []);

  async function transcribe(blob: Blob, signal: AbortSignal) {
    setState("transcribing");
    try {
      const data = await audioData(blob);
      if (signal.aborted || !data) return;
      const res = await api<{ text: string }>(`/api/providers/${encodeURIComponent(session.provider)}/audio/transcription`, {
        signal, sessionStore: session.storageScope ?? "",
        body: { project: session.project, workspace: session.workspace, model, audio: data, mime: blob.type.split(";")[0] },
      });
      if (signal.aborted) return;
      if (res.text.trim()) onText(res.text.trim());
      else toast("인식된 음성이 없습니다", "info");
    } catch (err) {
      if (!signal.aborted) toast("음성 인식 실패", "error", err instanceof ApiError ? err.message : undefined);
    } finally {
      if (!signal.aborted) setState("idle");
    }
  }

  async function start() {
    if (!model || state !== "idle") return;
    if (!navigator.mediaDevices?.getUserMedia || typeof MediaRecorder === "undefined") {
      toast("이 브라우저에서는 마이크 녹음을 지원하지 않습니다", "error");
      return;
    }
    setState("starting");
    const controller = new AbortController();
    request.current = controller;
    let stream: MediaStream | undefined;
    try {
      stream = await navigator.mediaDevices.getUserMedia({ audio: true });
      if (controller.signal.aborted) {
        stream.getTracks().forEach((track) => track.stop());
        return;
      }
      const mimeType = ["audio/webm", "audio/mp4"].find((mime) => MediaRecorder.isTypeSupported(mime));
      const recorder = new MediaRecorder(stream, mimeType ? { mimeType } : undefined);
      active.current = recorder;
      const chunks: Blob[] = [];
      let size = 0;
      recorder.ondataavailable = (event) => {
        size += event.data.size;
        if (size > 10 * 1024 * 1024) {
          dispose(recorder);
          active.current = null;
          setState("idle");
          toast("녹음이 10MB를 넘어 전송하지 않았습니다", "error");
        } else if (event.data.size) chunks.push(event.data);
      };
      recorder.onerror = () => {
        dispose(recorder);
        active.current = null;
        setState("idle");
        toast("마이크 녹음이 중단되었습니다", "error");
      };
      recorder.onstop = () => {
        dispose(recorder);
        active.current = null;
        if (controller.signal.aborted) return;
        if (!chunks.length) {
          setState("idle");
          toast("녹음된 음성이 없습니다", "info");
          return;
        }
        void transcribe(new Blob(chunks, { type: recorder.mimeType || mimeType || "audio/webm" }), controller.signal);
      };
      recorder.start(1000);
      setState("recording");
    } catch {
      stream?.getTracks().forEach((track) => track.stop());
      active.current = null;
      if (!controller.signal.aborted) {
        setState("idle");
        toast("마이크 권한과 녹음 장치를 확인하세요", "error");
      }
    }
  }

  const kinds: VoiceKind[] = session.readOnlyReview ? ["speech"] : ["transcription", "speech"];
  return (
    <>
      {/* While it records it stays, whatever becomes of the model: it is what ends the recording. */}
      {!session.readOnlyReview && (model || state !== "idle") && (
        <button type="button" data-voice-input
          title={recording ? "녹음 종료 및 음성 인식" : state === "transcribing" ? "음성 인식 중…" : `음성 입력 · ${model}`}
          aria-label={recording ? "녹음 중지" : "음성 입력"}
          disabled={!recording && state !== "idle"}
          onClick={() => recording ? active.current?.stop() : void start()}
          className={cn(BARE_ICON, recording && "bg-danger/20 text-danger")}>
          {recording ? <Square size={12} className="fill-current" /> : <Mic size={15} />}
        </button>
      )}
      <Modal open={settings} onOpenChange={onSettings} title="음성 모델"
        description="OpenCode가 확인한 모델입니다. 음성 입력과 응답 읽기를 사용하면 선택한 모델의 사용료가 발생할 수 있습니다.">
        <div className="space-y-4">
          {audio.error && <p role="alert" className="text-danger text-[13px]">{audio.error}</p>}
          {audio.loading ? <p className="text-dim text-[13px]">음성 모델을 확인하는 중…</p> : !audio.error && kinds.map((kind) => (
            <div key={kind} className="space-y-1.5">
              <div className="text-[13px] font-medium">{labels[kind]}</div>
              {audio.models[kind].length ? (
                <Select aria-label={labels[kind] + " 모델"} value={audio.selected[kind]} onChange={(e) => audio.choose(kind, e.target.value)}>
                  <option value="">모델 선택</option>
                  {audio.models[kind].map((name) => <option key={name} value={name}>{name}</option>)}
                </Select>
              ) : <p className="text-[13px] text-dim">이 기능에 사용할 수 있는 모델이 없습니다.</p>}
            </div>
          ))}
          <div className="flex justify-end gap-2">
            <Button variant="ghost" disabled={audio.loading} onClick={audio.reload}>다시 확인</Button>
            <Button variant="primary" onClick={() => onSettings(false)}>확인</Button>
          </div>
        </div>
      </Modal>
    </>
  );
}
