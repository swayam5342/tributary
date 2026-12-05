import type { ReactNode } from "react";

// Just enough colour to read the samples by: comments, strings, keywords, numbers, and
// shell and PowerShell commands, variables and flags. A sample whose label isn't here stays plain.
const STRING = String.raw`"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'`;
const NUMBER = String.raw`(?<![\w.])\d+(?:\.\d+)?(?![\w.])`;
const HASH_COMMENT = String.raw`(?<=^|\s)#.*`;
// A command starts a line or follows a pipe, &&, ; or $(. Capitals are variables being set.
const COMMAND = String.raw`(?<=^\s*|[|&;(]\s*)[a-z][\w-]*`;
const words = (list: string) => String.raw`\b(?:${list.split(" ").join("|")})\b`;

const SHELL = { command: COMMAND, comment: HASH_COMMENT, string: STRING, variable: String.raw`\$\{?\w+\}?`, keyword: String.raw`(?<=\s)--?[A-Za-z][\w-]*` };
const PYTHON = {
  comment: HASH_COMMENT,
  string: String.raw`"""[\s\S]*?"""|f?(?:${STRING})`,
  keyword: words("import from def for in if else elif while with as not and or is None True False return lambda"),
  number: NUMBER,
};
const JAVASCRIPT = {
  comment: String.raw`//.*`,
  string: String.raw`${STRING}|\`[^\`]*\``,
  keyword: words("import from const let async function await if else throw new return of for while null"),
  number: NUMBER,
};
const GO = {
  comment: String.raw`//.*`,
  string: String.raw`${STRING}|\`[^\`]*\``,
  keyword: words("package import func var type struct for range if else return nil defer const any"),
  number: NUMBER,
};
const POWERSHELL = { command: String.raw`(?<=^\s*|[|;]\s*)[A-Za-z][\w-]*`, comment: HASH_COMMENT, string: String.raw`@"[\s\S]*?"@|${STRING}`, variable: String.raw`\$\w+`, keyword: String.raw`(?<=\s)-[A-Za-z]\w*` };
const JSON_ = { key: String.raw`"(?:\\.|[^"\\\n])*"(?=\s*:)`, string: STRING, keyword: words("true false null"), number: NUMBER };

const compile = (rules: Record<string, string>) => new RegExp(Object.entries(rules).map(([kind, pattern]) => `(?<${kind}>${pattern})`).join("|"), "gm");

const BY_LABEL: Record<string, RegExp> = {
  curl: compile(SHELL),
  Shell: compile(SHELL),
  cron: compile(SHELL),
  Python: compile(PYTHON),
  "backup.py": compile(PYTHON),
  JavaScript: compile(JAVASCRIPT),
  Go: compile(GO),
  PowerShell: compile(POWERSHELL),
  JSON: compile(JSON_),
};

/** The code with each token it recognises wrapped in a span, by the sample's label. */
export function highlight(code: string, label: string): ReactNode {
  const pattern = BY_LABEL[label];
  if (!pattern) return code;
  const parts: ReactNode[] = [];
  let last = 0;
  for (const match of code.matchAll(pattern)) {
    const kind = Object.entries(match.groups ?? {}).find(([, value]) => value !== undefined)?.[0];
    parts.push(code.slice(last, match.index));
    parts.push(
      <span key={match.index} className={`tok-${kind}`}>
        {match[0]}
      </span>,
    );
    last = match.index + match[0].length;
  }
  parts.push(code.slice(last));
  return parts;
}
