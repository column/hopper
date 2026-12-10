// A step's argv shown as one line that pastes into bash or zsh as the same
// arguments. Plain words stay bare. Anything else is single-quoted, or
// double-quoted when it holds a single quote and nothing a double-quoted
// string expands. An argument with a control character uses $'...', so the
// line stays one line.

// zsh expands a word that starts with = to a command's path.
const bare = /^[A-Za-z0-9_@%+:,./-][A-Za-z0-9_@%+=:,./-]*$/;
const control = /[\x00-\x1f\x7f]/;
// Characters a double-quoted string treats specially, ! for history in zsh.
const doubleSpecial = /[$`\\"!]/;

const escapes: Record<string, string> = { "\n": "\\n", "\t": "\\t", "\r": "\\r", "\\": "\\\\", "'": "\\'" };

export function quote(arg: string): string {
  if (bare.test(arg)) return arg;
  if (control.test(arg)) return `$'${[...arg].map(ansiC).join("")}'`;
  if (arg.includes("'") && !doubleSpecial.test(arg)) return `"${arg}"`;
  return `'${arg.replaceAll("'", `'\\''`)}'`;
}

function ansiC(ch: string): string {
  if (escapes[ch]) return escapes[ch];
  if (control.test(ch)) return `\\x${ch.charCodeAt(0).toString(16).padStart(2, "0")}`;
  return ch;
}

export function commandLine(argv: string[]): string {
  return argv.map(quote).join(" ");
}
