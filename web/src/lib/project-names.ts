/**
 * Projects that share a name are told apart by where they live. For each
 * Project whose name another registered Project also has, this gives the
 * shortest tail of its directory that no other Project of that name shares,
 * without the last folder when that folder is the name itself: "…/work" for
 * an "api" in work/api next to one in forks/api, "…/a/clone" when another is
 * in b/clone/api, "…/first" for two Projects renamed to the same name in
 * the folders first and second. A Project with a unique name gets nothing,
 * so it looks as before.
 */
export function sameNameHints(projects: readonly { id: string; name: string; directory: string }[]): Map<string, string> {
  const byName = new Map<string, { id: string; name: string; parts: string[] }[]>();
  for (const p of projects) {
    const group = byName.get(p.name) ?? [];
    group.push({ id: p.id, name: p.name, parts: p.directory.split("/").filter(Boolean) });
    byName.set(p.name, group);
  }
  const hints = new Map<string, string>();
  for (const group of byName.values()) {
    if (group.length < 2) continue;
    for (const p of group) {
      const others = group.filter((o) => o !== p);
      let depth = 1;
      while (depth < p.parts.length && others.some((o) => tail(o.parts, depth) === tail(p.parts, depth))) depth++;
      const shown = p.parts.slice(-depth);
      // The name is already beside the hint: the folder that carries it is left
      // out, unless it is the one folder that tells this Project apart.
      if (shown.length > 1 && shown[shown.length - 1] === p.name) shown.pop();
      hints.set(p.id, `${depth < p.parts.length ? "…/" : "/"}${shown.join("/")}`);
    }
  }
  return hints;
}

function tail(parts: string[], depth: number) {
  return parts.slice(-depth).join("/");
}
