import { toast } from "../store/toast-store";

/** Copies text and says what was copied (`what` carries its particle: "경로를"); says so when the browser refuses. */
export async function copyText(text: string, what: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    toast(`${what} 복사했습니다`, "info");
    return true;
  } catch {
    toast(`${what} 복사하지 못했습니다`, "error", "브라우저가 클립보드 접근을 허용하지 않았습니다.");
    return false;
  }
}
