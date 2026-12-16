// The kept builder against a fresh build for every call, over a stream of
// batches as a transcript sees them: history read again now and then, live
// text growing, tools and reasoning coming and going, prompts sent and
// resolved. The kept one must show exactly the same list, and must not
// replace a message the overlay does not touch.
import { describe, expect, it } from "vitest";
import { buildDisplayMessages, createDisplayBuilder, EMPTY_OVERLAY, type LiveOverlay, type PendingPrompt } from "./conversation-state";
import type { Message } from "./types";

function random(seed: number) {
  let x = seed;
  return () => {
    x = (x * 1103515245 + 12345) % 2147483648;
    return x / 2147483648;
  };
}

describe("createDisplayBuilder", () => {
  for (const seed of [1, 7, 42, 2026]) {
    it(`shows what a fresh build shows, batch after batch (seed ${seed})`, () => {
      const rnd = random(seed);
      const pick = <T,>(xs: T[]) => xs[Math.floor(rnd() * xs.length)];
      let history: Message[] = [];
      let turn = 0;
      const grow = () => {
        history = [...history];
        for (let i = 0, n = 1 + Math.floor(rnd() * 3); i < n; i++, turn++) {
          history.push({ id: `u${turn}`, role: "user", text: `질문 ${turn}` });
          history.push({ id: `a${turn}`, role: "assistant", text: `답 ${turn}`, finish: rnd() < 0.7 ? "stop" : undefined });
        }
      };
      grow();
      let aliases: ReadonlyMap<string, string> = new Map();
      let pending: PendingPrompt[] = [];
      let overlay: LiveOverlay = EMPTY_OVERLAY;
      let seq = 0;
      const kept = createDisplayBuilder();
      for (let batch = 0; batch < 400; batch++) {
        const r = rnd();
        if (r < 0.08) grow();
        else if (r < 0.12) aliases = new Map([[pick(history).id, `pending:${batch}`]]);
        else if (r < 0.18) {
          const user = pick(history.filter((m) => m.role === "user"));
          pending = [
            ...pending,
            {
              key: `pending:p${batch}`,
              requestId: `p${batch}`,
              messageId: rnd() < 0.5 ? user.id : undefined,
              text: rnd() < 0.5 ? user.text : `새 글 ${batch}`,
              parts: [],
              state: pick(["sending", "accepted", "uncertain", "failed"] as const),
              matchById: rnd() < 0.5,
              baselineUserIds: [],
              seq: ++seq,
              steer: false,
            } as PendingPrompt,
          ];
        } else if (r < 0.2) pending = [];
        else {
          const target = rnd() < 0.8 ? pick(history).id : `live${batch % 5}`;
          const messages = { ...overlay.messages, [target]: { text: `${overlay.messages[target]?.text ?? ""}글 `, seq: ++seq, run: 1 } };
          const tools =
            rnd() < 0.3
              ? { ...overlay.tools, [`t${batch % 4}`]: { key: `t${batch % 4}`, call: `c${batch % 4}`, name: "bash", status: "running", messageID: rnd() < 0.7 ? target : undefined, seq: ++seq } }
              : overlay.tools;
          const reasoning = rnd() < 0.2 ? { id: target, text: `생각 ${batch}` } : overlay.reasoning;
          overlay = { ...overlay, messages, tools, reasoning, current: target };
        }
        const shown = kept(history, overlay, pending, aliases);
        expect(shown).toEqual(buildDisplayMessages(history, overlay, pending, aliases));
        // A message the overlay does not touch is history's own object, or
        // the same keyed copy as in the batch before.
        const touched = new Set([...Object.keys(overlay.messages), ...Object.values(overlay.tools).map((t) => t.messageID ?? overlay.current), overlay.reasoning?.id]);
        const again = kept(history, overlay, pending, aliases);
        history.forEach((m, i) => {
          if (touched.has(m.id)) return;
          expect(again[i]).toBe(shown[i]);
          if (!aliases.has(m.id) && !pending.length) expect(shown[i]).toBe(m);
        });
      }
    });
  }
});
