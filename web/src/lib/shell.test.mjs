// Run with `npm test`, which compiles shell.ts first.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { test } from "node:test";
import { commandLine, quote } from "../../.test-out/lib/shell.js";

test("plain words stay bare", () => {
  assert.equal(commandLine(["kubectl", "get", "pods", "-o", "json", "--selector=app=api,tier=web"]), "kubectl get pods -o json --selector=app=api,tier=web");
  assert.equal(quote("arn:aws:iam::123456789012:role/eng-ops"), "arn:aws:iam::123456789012:role/eng-ops");
});

test("anything a shell would read differently is single-quoted", () => {
  assert.equal(quote(""), "''");
  assert.equal(quote("two words"), "'two words'");
  assert.equal(quote("it's"), `"it's"`);
  assert.equal(quote("it's $5"), `'it'\\''s $5'`);
  assert.equal(quote(`say "it's"`), `'say "it'\\''s"'`);
  assert.equal(quote("$HOME"), "'$HOME'");
  assert.equal(quote("*.json"), "'*.json'");
  assert.equal(quote("{{update_id}}"), "'{{update_id}}'");
  assert.equal(quote("~/x"), "'~/x'");
  assert.equal(quote("a;b|c&d`e`"), "'a;b|c&d`e`'");
  assert.equal(quote("--query=Reservations[].Instances[?State.Name=='running']"), `"--query=Reservations[].Instances[?State.Name=='running']"`);
});

test("control characters keep the command on one line", () => {
  assert.equal(quote("a\nb"), "$'a\\nb'");
  assert.equal(quote("tab\there 'q' \\"), "$'tab\\there \\'q\\' \\\\'");
  assert.equal(quote("bell\x07"), "$'bell\\x07'");
  assert.ok(!commandLine(["echo", "a\nb\r"]).includes("\n"));
});

test("characters outside ASCII are kept as they are, quoted", () => {
  assert.equal(quote("“prod”"), "'“prod”'");
  assert.equal(quote("a\u00a0b"), "'a\u00a0b'");
});

// The line, pasted into bash or zsh, gives back exactly the arguments it came from.
const tricky = ["", "two words", "it's", "it's $HOME", "!it's", `"it's"`, "it's \\n", "$HOME", "*", "a\nb", "tab\t'q'\\", "bell\x07", "“x”", "--q=[?a=='b']", "-", "{{id}}", "!x", "=ls", "~"];

for (const shell of ["bash", "zsh"]) {
  test(`${shell} reads the line back as the same arguments`, () => {
    const out = execFileSync(shell, ["-c", `printf '%s\\0' ${commandLine(tricky)}`]);
    assert.deepEqual(out.toString("utf8").split("\0").slice(0, -1), tricky);
  });
}

test("a word starting with = is quoted for zsh", () => {
  assert.equal(quote("=ls"), "'=ls'");
  assert.equal(quote("a=b"), "a=b");
});
