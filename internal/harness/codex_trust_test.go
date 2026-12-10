package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrustCodexFolders(t *testing.T) {
	const dir = "/w/hopper/ENG-1"
	const entry = "[projects.\"/w/hopper/ENG-1\"]\ntrust_level = \"trusted\"\n"
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "no file", in: "", want: entry},
		{
			name: "appended after everything else, byte for byte",
			in:   "model = \"gpt-5\" # mine\n\n[projects.\"/other\"]\ntrust_level = \"trusted\"\n",
			want: "model = \"gpt-5\" # mine\n\n[projects.\"/other\"]\ntrust_level = \"trusted\"\n\n" + entry,
		},
		{
			name: "a file without a final newline",
			in:   "model = \"gpt-5\"",
			want: "model = \"gpt-5\"\n\n" + entry,
		},
		{
			name: "already trusted, as tape writes it",
			in:   "[projects]\n  [projects.'/w/hopper/ENG-1']\n    trust_level = 'trusted'\n",
			want: "[projects]\n  [projects.'/w/hopper/ENG-1']\n    trust_level = 'trusted'\n",
		},
		{
			name: "untrusted is set to trusted in place",
			in:   "[projects.\"/w/hopper/ENG-1\"] # added by codex\ntrust_level = \"untrusted\"\nnote = 1\n\n[tui]\nx = 1\n",
			want: "[projects.\"/w/hopper/ENG-1\"] # added by codex\ntrust_level = \"trusted\"\nnote = 1\n\n[tui]\nx = 1\n",
		},
		{
			name: "a table with no trust_level gets one",
			in:   "[projects.\"/w/hopper/ENG-1\"]\nnote = 1\n[tui]\ntrust_level = \"untrusted\"\n",
			want: "[projects.\"/w/hopper/ENG-1\"]\ntrust_level = \"trusted\"\nnote = 1\n[tui]\ntrust_level = \"untrusted\"\n",
		},
		{
			name: "a header inside a multi-line string is not a header",
			in:   "instructions = \"\"\"\n[projects.\"/w/hopper/ENG-1\"]\n\"\"\"\n[projects.\"/w/hopper/ENG-1\"]\ntrust_level = \"untrusted\"\n",
			want: "instructions = \"\"\"\n[projects.\"/w/hopper/ENG-1\"]\n\"\"\"\n[projects.\"/w/hopper/ENG-1\"]\ntrust_level = \"trusted\"\n",
		},
		{
			name: "whitespace around the dot and inside the brackets",
			in:   "[ projects . \"/w/hopper/ENG-1\" ]  # spaced\ntrust_level=\"untrusted\"\n",
			want: "[ projects . \"/w/hopper/ENG-1\" ]  # spaced\ntrust_level = \"trusted\"\n",
		},
		{
			name: "an escaped key names the same project",
			in:   "[\"projects\".\"\\u002Fw/hopper/ENG-1\"]\ntrust_level = \"trusted\"\n",
			want: "[\"projects\".\"\\u002Fw/hopper/ENG-1\"]\ntrust_level = \"trusted\"\n",
		},
		{
			name: "triple quotes in a comment or a string open no multi-line string",
			in:   "# Example: \"\"\"\nx = '\"\"\"'\ny = \"'''\"\n[projects.\"/w/hopper/ENG-1\"]\ntrust_level = \"untrusted\"\n",
			want: "# Example: \"\"\"\nx = '\"\"\"'\ny = \"'''\"\n[projects.\"/w/hopper/ENG-1\"]\ntrust_level = \"trusted\"\n",
		},
		{
			name: "paths that only contain the dir are other dirs",
			in:   "[projects.\"/w/hopper/ENG-10\"]\n[projects.\"/x/w/hopper/ENG-1\"]\n",
			want: "[projects.\"/w/hopper/ENG-10\"]\n[projects.\"/x/w/hopper/ENG-1\"]\n\n" + entry,
		},
		{
			name: "a nested array in the table is not a header",
			in:   "[projects.\"/w/hopper/ENG-1\"]\nextra = [\n  [\"a\", \"]\"],\n  { b = 1 },\n]\ntrust_level = \"untrusted\"\n",
			want: "[projects.\"/w/hopper/ENG-1\"]\nextra = [\n  [\"a\", \"]\"],\n  { b = 1 },\n]\ntrust_level = \"trusted\"\n",
		},
		{
			name: "a quoted trust_level key is set in place",
			in:   "[projects.\"/w/hopper/ENG-1\"]\n  \"trust_level\" = \"untrusted\" # was\n",
			want: "[projects.\"/w/hopper/ENG-1\"]\n  trust_level = \"trusted\"\n",
		},
		{
			name: "another project's table is left alone",
			in:   "[projects.\"/w/hopper/ENG-10\"]\ntrust_level = \"untrusted\"\n",
			want: "[projects.\"/w/hopper/ENG-10\"]\ntrust_level = \"untrusted\"\n\n" + entry,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if tt.in != "" {
				if err := os.WriteFile(path, []byte(tt.in), 0o640); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if err := TrustCodexFolders(path, dir); err != nil {
					t.Fatalf("trust: %v", err)
				}
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tt.want)
			}
			wantMode := os.FileMode(0o640)
			if tt.in == "" {
				wantMode = 0o600
			}
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != wantMode {
				t.Errorf("mode: %v %v, want %v", info, err, wantMode)
			}
		})
	}
}

func TestTrustCodexFoldersRefusesWhatItCannotEditSafely(t *testing.T) {
	const dir = "/w/hopper/ENG-1"
	for name, in := range map[string]string{
		"inline projects table":                  "projects = { \"/other\" = { trust_level = \"trusted\" } }\n",
		"dotted key":                             "projects.\"/w/hopper/ENG-1\".trust_level = \"untrusted\"\n",
		"key in [projects]":                      "[projects]\n\"/w/hopper/ENG-1\" = { trust_level = \"untrusted\" }\n",
		"the table twice":                        "[projects.\"/w/hopper/ENG-1\"]\n[projects.'/w/hopper/ENG-1']\n",
		"the table twice, spaced":                "[projects.\"/w/hopper/ENG-1\"]\n[ projects . '/w/hopper/ENG-1' ]\n",
		"an unreadable header":                   "[projects.\"/w/hopper/ENG-1\" extra]\ntrust_level = \"untrusted\"\n",
		"a bad escape in a header":               "[projects.\"/w/hopper/ENG-1\\q\"]\n",
		"an escaped projects in a broken header": "[\"proj\\u0065cts\".\"/w/hopper/ENG-1\"\n",
		"trust_level twice":                      "[projects.\"/w/hopper/ENG-1\"]\ntrust_level = \"untrusted\"\ntrust_level = \"trusted\"\n",
		"an array of projects":                   "[[projects]]\npath = \"/other\"\n",
		"a key in a subtable":                    "[projects.\"/w/hopper/ENG-1\".extra]\nx = 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(in), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := TrustCodexFolders(path, dir); !errors.Is(err, ErrCodexConfigUnsafe) {
				t.Fatalf("got %v, want ErrCodexConfigUnsafe", err)
			}
			if got, _ := os.ReadFile(path); string(got) != in {
				t.Errorf("the file changed:\n%s", got)
			}
		})
	}
}

func TestTrustCodexNeverAppendsWhenTheDirIsNamedElsewhere(t *testing.T) {
	const dir = "/w/hopper/ENG-1"
	for name, in := range map[string]string{
		"a value":                    "notify = [\"/w/hopper/ENG-1/done.sh\"]\n",
		"a comment":                  "# [projects.\"/w/hopper/ENG-1\"] is trusted below\n",
		"a literal string":           "x = '/w/hopper/ENG-1'\n",
		"a unicode escape":           "x = \"\\u002Fw/hopper/ENG-1\"\n",
		"a long unicode escape":      "x = \"/w/hopper/ENG\\U0000002D1\"\n",
		"an escaped quote around it": "x = \"\\\"/w/hopper/ENG-1\\\"\"\n",
		"inside a multi-line string": "x = \"\"\"\n[projects.\"/w/hopper/ENG-1\"]\n\"\"\"\n",
		"a header the scanner skips": "x = '''\n'''[projects.\"/w/hopper/ENG-1\"]\n",
		"at the very end":            "x = 1 # /w/hopper/ENG-1",
		"a table for a path under":   "[projects.\"/w/hopper/ENG-1/sub\"]\ntrust_level = \"trusted\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(in), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := TrustCodexFolders(path, dir); !errors.Is(err, ErrCodexConfigUnsafe) {
				t.Fatalf("got %v, want ErrCodexConfigUnsafe", err)
			}
			if got, _ := os.ReadFile(path); string(got) != in {
				t.Errorf("the file changed:\n%s", got)
			}
		})
	}
}

func TestTrustCodexWritesTheDirAndItsResolvedPath(t *testing.T) {
	codexHome := t.TempDir()
	t.Setenv("CODEX_HOME", codexHome)
	real := filepath.Join(t.TempDir(), "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if err := TrustCodex(context.Background(), link); err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(link)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{link, resolved} {
		if !strings.Contains(string(got), "[projects."+tomlBasicString(dir)+"]\ntrust_level = \"trusted\"\n") {
			t.Errorf("no trusted table for %s:\n%s", dir, got)
		}
	}
}

func TestTomlBasicString(t *testing.T) {
	if got := tomlBasicString("/a \"b\"\\c\td"); got != `"/a \"b\"\\c\u0009d"` {
		t.Errorf("got %s", got)
	}
}
