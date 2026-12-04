import { createContext, useContext } from "react";
export function relativeReference(raw: string, directory?: string) {
  const path =
    directory && raw.startsWith(directory.replace(/\/$/, "") + "/")
      ? raw.slice(directory.replace(/\/$/, "").length + 1)
      : raw;
  return path &&
    path.length <= 1024 &&
    !/[\\:\u0000-\u001f\u007f]/.test(path) &&
    path.split("/").every((part) => part && ![".", "..", ".git"].includes(part))
    ? path
    : undefined;
}
export const WorkspaceReference = createContext<
  | {
      directory: string;
      open: (path: string, diff: boolean, trigger: HTMLButtonElement) => void;
    }
  | undefined
>(undefined);
export function Reference({
  path,
  diff = false,
  label = path,
}: {
  path: string;
  diff?: boolean;
  label?: string;
}) {
  const owner = useContext(WorkspaceReference);
  const relative = relativeReference(path, owner?.directory);
  return owner && relative ? (
    <button
      type="button"
      className="work-reference"
      onClick={(e) => owner.open(relative, diff, e.currentTarget)}
    >
      {label}
    </button>
  ) : (
    <code>{label}</code>
  );
}
