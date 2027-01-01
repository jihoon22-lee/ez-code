// A text of the settings: it is kept when its field is left or Enter is pressed.
import { useState, type ComponentProps } from "react";
import { Input } from "../../ui/primitives";

/** `save` says whether the text was kept. What was not stays in the field. Escape takes the kept one back. */
export function SavedText({ value, save, busy, ...field }: {
  value: string;
  save: (text: string) => Promise<boolean>;
  busy?: boolean;
} & Omit<ComponentProps<typeof Input>, "value" | "onChange">) {
  const [typed, setTyped] = useState<string | null>(null);

  async function keep() {
    if (typed === null || busy) return;
    if (typed.trim() === value || (await save(typed.trim()))) setTyped(null);
  }

  return (
    <Input
      size="32"
      autoComplete="off"
      spellCheck={false}
      {...field}
      value={typed ?? value}
      // Without the focus, what is typed next would go nowhere.
      readOnly={busy}
      onChange={(e) => setTyped(e.target.value)}
      onBlur={() => void keep()}
      onKeyDown={(e) => {
        if (e.key === "Enter" && !e.nativeEvent.isComposing) void keep();
        if (e.key === "Escape") setTyped(null);
      }}
    />
  );
}
