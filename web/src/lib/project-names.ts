/**
 * Projects that share a name are told apart by where they live. For each
 * Project whose name another registered Project also has, this gives the
 * shortest tail of its parent directory that no other Project of that name
 * shares ("work", then "a/work" if another one is under "b/work", and so on).
 * A Project with a unique name gets nothing, so it looks as before.
 */
export function sameNameHints(projects: readonly { id: string; name: string; directory: string }[]): Map<string, string> {
  const byName = new Map<string, { id: string; parents: string[] }[]>();
  for (const p of projects) {
    const parts = p.directory.split("/").filter(Boolean);
    const group = byName.get(p.name) ?? [];
    group.push({ id: p.id, parents: parts.slice(0, -1) });
    byName.set(p.name, group);
  }
  const hints = new Map<string, string>();
  for (const group of byName.values()) {
    if (group.length < 2) continue;
    for (const p of group) {
      const others = group.filter((o) => o !== p);
      let depth = 1;
      while (depth < p.parents.length && others.some((o) => tail(o.parents, depth) === tail(p.parents, depth))) depth++;
      const shown = tail(p.parents, depth);
      hints.set(p.id, depth < p.parents.length ? `…/${shown}` : `/${shown}`);
    }
  }
  return hints;
}

function tail(parts: string[], depth: number) {
  return parts.slice(-depth).join("/");
}
