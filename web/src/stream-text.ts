import type { Message } from "./lib/types";

const utf8 = new TextEncoder();

export type TextDelta = {
  id: string;
  offset: number;
  delta: string;
  truncated?: boolean;
  unverified?: boolean;
};

// A snapshot is an absolute anchor. Offsets are UTF-8 byte counts, including
// for JS surrogate pairs. Normal appends only encode the incoming fragment.
export class StreamText {
  private current?: Message;
  private bytes = 0;

  reset(message: Message) {
    this.current = message;
    this.bytes = utf8.encode(message.text).byteLength;
  }

  append(update: TextDelta): Message | "gap" | undefined {
    if (!Number.isSafeInteger(update.offset) || update.offset < 0 || typeof update.delta !== "string")
      return "gap";
    if (this.current?.id !== update.id) {
      if (update.offset !== 0) return "gap";
      this.reset({ id: update.id, role: "assistant", text: "" });
    }
    const bytes = utf8.encode(update.delta).byteLength;
    if (update.offset !== this.bytes) {
      if (update.offset + bytes <= this.bytes) return; // replay of an applied fragment
      return "gap";
    }
    const message: Message = {
      id: update.id, role: "assistant", text: this.current!.text + update.delta,
      truncated: update.truncated, unverified: update.unverified,
    };
    this.current = message;
    this.bytes += bytes;
    return message;
  }
}
