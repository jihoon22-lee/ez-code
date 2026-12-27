import { StreamLanguage, type StreamParser } from "@codemirror/language";

function wordList(words: string): Set<string> {
  return new Set(words.split(" "));
}

function makeLineLanguage(config: {
  keywords: Set<string>;
  atoms?: Set<string>;
  lineComment?: string;
  blockComment?: [string, string];
  caseInsensitive?: boolean;
  variablePrefix?: string;
  headingBracket?: boolean;
}): StreamParser<{ inBlock: boolean }> {
  return {
    startState: () => ({ inBlock: false }),
    token(stream, state) {
      if (state.inBlock && config.blockComment) {
        const end = config.blockComment[1];
        if (stream.skipTo(end)) {
          stream.pos += end.length;
          state.inBlock = false;
        } else {
          stream.skipToEnd();
        }
        return "comment";
      }
      if (stream.eatSpace()) return null;

      if (config.lineComment && stream.match(config.lineComment)) {
        stream.skipToEnd();
        return "comment";
      }
      if (config.blockComment && stream.match(config.blockComment[0])) {
        state.inBlock = true;
        return "comment";
      }
      if (config.headingBracket && stream.sol() && stream.match(/^\[+[^\]]+\]+/)) {
        return "meta";
      }
      const ch = stream.peek();
      if (ch === '"' || ch === "'" || ch === "`") {
        const quote = stream.next();
        let escaped = false;
        while (!stream.eol()) {
          const next = stream.next();
          if (next === quote && !escaped) break;
          escaped = !escaped && next === "\\";
        }
        return "string";
      }
      if (config.variablePrefix && ch === config.variablePrefix) {
        stream.next();
        if (stream.eat("{")) {
          stream.eatWhile(/[^}]/);
          stream.eat("}");
        } else {
          stream.eatWhile(/[A-Za-z0-9_]/);
        }
        return "variableName";
      }
      if (stream.match(/^0x[0-9a-fA-F_]+/) || stream.match(/^\d+(?:\.\d+)?/)) {
        return "number";
      }
      if (stream.match(/^[A-Za-z_][A-Za-z0-9_-]*/)) {
        const raw = stream.current();
        const lookup = config.caseInsensitive ? raw.toLowerCase() : raw;
        if (config.keywords.has(lookup)) return "keyword";
        if (config.atoms?.has(lookup)) return "atom";
        return "variableName";
      }
      stream.next();
      return null;
    },
  };
}

const shellLang = StreamLanguage.define(
  makeLineLanguage({
    keywords: wordList(
      "if then else elif fi for while until do done case esac in function select return exit break continue local export readonly unset shift trap source alias",
    ),
    atoms: wordList("true false"),
    lineComment: "#",
    variablePrefix: "$",
  }),
);

const sqlLang = StreamLanguage.define(
  makeLineLanguage({
    keywords: wordList(
      "select from where join left right inner outer full on as group by order having limit offset insert into values update set delete create alter drop table index view trigger begin commit rollback pragma union all distinct and or not in is like exists case when then else end with recursive",
    ),
    atoms: wordList("null true false primary key foreign references unique default autoincrement integer text real blob"),
    lineComment: "--",
    blockComment: ["/*", "*/"],
    caseInsensitive: true,
  }),
);

const tomlLang = StreamLanguage.define(
  makeLineLanguage({
    keywords: wordList("true false"),
    atoms: wordList("inf nan"),
    lineComment: "#",
    headingBracket: true,
  }),
);

const cppLang = StreamLanguage.define(
  makeLineLanguage({
    keywords: wordList(
      "auto break case catch char class const constexpr continue default delete do double else enum explicit extern float for friend goto if inline int long mutable namespace new noexcept operator private protected public return short signed sizeof static struct switch template this throw try typedef typename union unsigned using virtual void volatile while include define ifdef ifndef endif pragma",
    ),
    atoms: wordList("true false nullptr NULL"),
    lineComment: "//",
    blockComment: ["/*", "*/"],
  }),
);

const dockerLang = StreamLanguage.define(
  makeLineLanguage({
    keywords: wordList(
      "from run cmd label maintainer expose env add copy entrypoint volume user workdir arg onbuild stopsignal healthcheck shell as",
    ),
    atoms: wordList("true false"),
    lineComment: "#",
    variablePrefix: "$",
    caseInsensitive: true,
  }),
);

/** Returns a lightweight CodeMirror StreamLanguage extension for additional languages. */
export function loadExtraEditorLanguage(filePath: string): unknown[] {
  const base = filePath.split("/").pop()?.toLowerCase() ?? "";
  const ext = base.includes(".") ? base.split(".").pop() ?? "" : "";
  if (base === "dockerfile" || ext === "dockerfile") return [dockerLang];
  if (["sh", "bash", "zsh", "env", "fish"].includes(ext) || base === ".bashrc" || base === ".zshrc") {
    return [shellLang];
  }
  if (ext === "sql") return [sqlLang];
  if (ext === "toml") return [tomlLang];
  if (["c", "h", "cpp", "cc", "cxx", "hpp", "hh"].includes(ext)) return [cppLang];
  return [];
}
