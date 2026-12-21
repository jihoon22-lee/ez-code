// Safe, zero-eval reactive expression parser & evaluator for A2UI Tier B cards.
// Strictly CSP-safe (no eval / new Function), bounded in length, depth, and steps.

export type A2UIState = Record<string, unknown>;

type Token =
  | { t: "num"; v: number }
  | { t: "str"; v: string }
  | { t: "bool"; v: boolean }
  | { t: "null" }
  | { t: "var"; v: string }
  | { t: "ident"; v: string }
  | { t: "op"; v: string }
  | { t: "punc"; v: string };

const MAX_EXPR_LEN = 512;
const MAX_DEPTH = 16;
const MAX_STEPS = 200;
const FORBIDDEN_KEYS = new Set(["__proto__", "constructor", "prototype"]);

function tokenize(src: string): Token[] {
  const out: Token[] = [];
  let i = 0;
  while (i < src.length) {
    const ch = src[i];
    if (/\s/.test(ch)) {
      i++;
      continue;
    }
    if (ch >= "0" && ch <= "9") {
      let end = i;
      while (end < src.length && /[0-9.]/.test(src[end])) end++;
      const n = Number(src.slice(i, end));
      if (!Number.isFinite(n)) throw new Error("invalid number");
      out.push({ t: "num", v: n });
      i = end;
      continue;
    }
    if (ch === '"' || ch === "'") {
      const quote = ch;
      let s = "";
      i++;
      while (i < src.length && src[i] !== quote) {
        if (src[i] === "\\" && i + 1 < src.length) {
          i++;
        }
        s += src[i++];
      }
      if (i >= src.length) throw new Error("unterminated string");
      i++;
      out.push({ t: "str", v: s });
      continue;
    }
    if (ch === "$") {
      let end = i + 1;
      while (end < src.length && /[A-Za-z0-9_.-]/.test(src[end])) end++;
      const name = src.slice(i + 1, end);
      if (!name) throw new Error("empty variable");
      out.push({ t: "var", v: name });
      i = end;
      continue;
    }
    if (ch === "@" && src[i + 1] === "/") {
      let end = i + 2;
      while (end < src.length && /[A-Za-z0-9_./-]/.test(src[end])) end++;
      const name = src.slice(i + 2, end).replace(/\//g, ".");
      if (!name) throw new Error("empty path");
      out.push({ t: "var", v: name });
      i = end;
      continue;
    }
    if (/[A-Za-z_]/.test(ch)) {
      let end = i + 1;
      while (end < src.length && /[A-Za-z0-9_]/.test(src[end])) end++;
      const word = src.slice(i, end);
      if (word === "true" || word === "false") out.push({ t: "bool", v: word === "true" });
      else if (word === "null") out.push({ t: "null" });
      else out.push({ t: "ident", v: word });
      i = end;
      continue;
    }
    const two = src.slice(i, i + 2);
    if (["==", "!=", "<=", ">=", "&&", "||", "??"].includes(two)) {
      out.push({ t: "op", v: two });
      i += 2;
      continue;
    }
    if ("+-*/%<>!?".includes(ch)) {
      out.push({ t: "op", v: ch });
      i++;
      continue;
    }
    if ("(),:".includes(ch)) {
      out.push({ t: "punc", v: ch });
      i++;
      continue;
    }
    throw new Error(`unexpected token: ${ch}`);
  }
  return out;
}

function readStatePath(state: A2UIState, path: string): unknown {
  const parts = path.split(".");
  let cur: unknown = state;
  for (const part of parts) {
    if (!part || FORBIDDEN_KEYS.has(part)) return undefined;
    if (cur === null || cur === undefined || typeof cur !== "object") return undefined;
    cur = (cur as Record<string, unknown>)[part];
  }
  return cur;
}

function toNum(v: unknown): number {
  if (typeof v === "number") return Number.isFinite(v) ? v : 0;
  if (typeof v === "boolean") return v ? 1 : 0;
  if (typeof v === "string") {
    const n = Number(v.trim());
    return Number.isFinite(n) ? n : 0;
  }
  return 0;
}

function callBuiltin(name: string, args: unknown[]): unknown {
  switch (name) {
    case "round": {
      const val = toNum(args[0]);
      const digits = Math.max(0, Math.min(6, Math.trunc(toNum(args[1] ?? 0))));
      const factor = 10 ** digits;
      return Math.round(val * factor) / factor;
    }
    case "fmt": {
      const val = toNum(args[0]);
      const digits = args.length >= 2 ? Math.max(0, Math.min(6, Math.trunc(toNum(args[1])))) : undefined;
      return val.toLocaleString("en-US", digits !== undefined ? { minimumFractionDigits: digits, maximumFractionDigits: digits } : undefined);
    }
    case "min":
      return args.length === 0 ? 0 : Math.min(...args.map(toNum));
    case "max":
      return args.length === 0 ? 0 : Math.max(...args.map(toNum));
    case "abs":
      return Math.abs(toNum(args[0]));
    case "clamp": {
      const x = toNum(args[0]);
      const lo = toNum(args[1]);
      const hi = toNum(args[2]);
      return Math.min(hi, Math.max(lo, x));
    }
    case "count": {
      const v = args[0];
      if (Array.isArray(v)) return v.length;
      if (typeof v === "string") return v.length;
      return 0;
    }
    case "sum": {
      const arr = args[0];
      const key = typeof args[1] === "string" ? args[1] : undefined;
      if (!Array.isArray(arr)) return 0;
      if (key && FORBIDDEN_KEYS.has(key)) return 0;
      let total = 0;
      for (const item of arr) {
        if (key && item && typeof item === "object") {
          total += toNum((item as Record<string, unknown>)[key]);
        } else {
          total += toNum(item);
        }
      }
      return total;
    }
    default:
      throw new Error(`unknown function: ${name}`);
  }
}

export function evaluateA2UIExpr(expr: string, state: A2UIState): unknown {
  const trimmed = expr.trim();
  if (!trimmed || trimmed.length > MAX_EXPR_LEN) return undefined;
  let tokens: Token[];
  try {
    tokens = tokenize(trimmed);
  } catch {
    return undefined;
  }
  if (tokens.length === 0) return undefined;

  let pos = 0;
  let steps = 0;

  const peek = () => tokens[pos];
  const isTok = (t: "op" | "punc", ...vals: string[]) => {
    const tok = tokens[pos];
    return Boolean(tok && tok.t === t && vals.includes(tok.v));
  };
  const consume = () => {
    if (++steps > MAX_STEPS) throw new Error("step limit");
    return tokens[pos++];
  };

  function parseTernary(depth: number): unknown {
    if (depth > MAX_DEPTH) throw new Error("depth limit");
    const cond = parseNullish(depth);
    if (isTok("op", "?")) {
      consume();
      const yes = parseTernary(depth + 1);
      if (!isTok("punc", ":")) throw new Error("expected :");
      consume();
      const no = parseTernary(depth + 1);
      return cond ? yes : no;
    }
    return cond;
  }

  function parseNullish(depth: number): unknown {
    let left = parseOr(depth);
    while (isTok("op", "??")) {
      consume();
      const right = parseOr(depth);
      left = left ?? right;
    }
    return left;
  }

  function parseOr(depth: number): unknown {
    let left = parseAnd(depth);
    while (isTok("op", "||")) {
      consume();
      const right = parseAnd(depth);
      left = Boolean(left) || Boolean(right);
    }
    return left;
  }

  function parseAnd(depth: number): unknown {
    let left = parseEquality(depth);
    while (isTok("op", "&&")) {
      consume();
      const right = parseEquality(depth);
      left = Boolean(left) && Boolean(right);
    }
    return left;
  }

  function parseEquality(depth: number): unknown {
    let left = parseCompare(depth);
    while (isTok("op", "==", "!=")) {
      const op = (consume() as { t: "op"; v: string }).v;
      const right = parseCompare(depth);
      left = op === "==" ? left === right : left !== right;
    }
    return left;
  }

  function parseCompare(depth: number): unknown {
    let left = parseAdditive(depth);
    while (isTok("op", "<", "<=", ">", ">=")) {
      const op = (consume() as { t: "op"; v: string }).v;
      const right = parseAdditive(depth);
      const ln = toNum(left);
      const rn = toNum(right);
      if (op === "<") left = ln < rn;
      else if (op === "<=") left = ln <= rn;
      else if (op === ">") left = ln > rn;
      else left = ln >= rn;
    }
    return left;
  }

  function parseAdditive(depth: number): unknown {
    let left = parseMultiplicative(depth);
    while (isTok("op", "+", "-")) {
      const op = (consume() as { t: "op"; v: string }).v;
      const right = parseMultiplicative(depth);
      if (op === "+") {
        if (typeof left === "string" || typeof right === "string") {
          left = `${left ?? ""}${right ?? ""}`;
        } else {
          left = toNum(left) + toNum(right);
        }
      } else {
        left = toNum(left) - toNum(right);
      }
    }
    return left;
  }

  function parseMultiplicative(depth: number): unknown {
    let left = parseUnary(depth);
    while (isTok("op", "*", "/", "%")) {
      const op = (consume() as { t: "op"; v: string }).v;
      const right = parseUnary(depth);
      const ln = toNum(left);
      const rn = toNum(right);
      if (op === "*") left = ln * rn;
      else if (op === "/") left = rn === 0 ? 0 : ln / rn;
      else left = rn === 0 ? 0 : ln % rn;
    }
    return left;
  }

  function parseUnary(depth: number): unknown {
    if (isTok("op", "-")) {
      consume();
      return -toNum(parseUnary(depth + 1));
    }
    if (isTok("op", "!")) {
      consume();
      return !parseUnary(depth + 1);
    }
    return parsePrimary(depth);
  }

  function parsePrimary(depth: number): unknown {
    if (depth > MAX_DEPTH) throw new Error("depth limit");
    const tok = consume();
    if (!tok) throw new Error("unexpected eof");
    if (tok.t === "num" || tok.t === "str" || tok.t === "bool") return tok.v;
    if (tok.t === "null") return null;
    if (tok.t === "var") return readStatePath(state, tok.v);
    if (tok.t === "ident") {
      if (isTok("punc", "(")) {
        consume();
        const args: unknown[] = [];
        if (!isTok("punc", ")")) {
          while (true) {
            args.push(parseTernary(depth + 1));
            if (isTok("punc", ",")) {
              consume();
              continue;
            }
            break;
          }
        }
        if (!isTok("punc", ")")) throw new Error("expected )");
        consume();
        return callBuiltin(tok.v, args);
      }
      return readStatePath(state, tok.v);
    }
    if (tok.t === "punc" && tok.v === "(") {
      const inner = parseTernary(depth + 1);
      if (!isTok("punc", ")")) throw new Error("expected )");
      consume();
      return inner;
    }
    throw new Error("unexpected token");
  }

  void peek;

  try {
    const result = parseTernary(0);
    if (pos !== tokens.length) return undefined;
    return result;
  } catch {
    return undefined;
  }
}

export function formatA2UIValue(v: unknown): string {
  if (v === undefined || v === null) return "";
  if (typeof v === "number") return Number.isFinite(v) ? String(v) : "";
  if (typeof v === "boolean") return v ? "true" : "false";
  if (typeof v === "string") return v;
  return "";
}

export function interpolateA2UIText(template: string, state: A2UIState): string {
  if (!template.includes("{{")) return template;
  return template.replace(/\{\{([^}]{1,512})\}\}/g, (_match, expr: string) => {
    const value = evaluateA2UIExpr(expr, state);
    return value === undefined ? "" : formatA2UIValue(value);
  });
}
