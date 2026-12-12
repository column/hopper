package run

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/validate"
)

const readLoop = `for ns in api billing ledger; do
  kubectl --context eks-staging -n "$ns" get pods -o name
done < /dev/null
cat ids.txt
`

func writeRunDir(t *testing.T, runFile string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "run.yaml")
	if err := os.WriteFile(path, []byte(runFile), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func scriptRequest(files ...Attachment) Request {
	return Request{
		Site:    SiteLaptop,
		Summary: "List pods in three namespaces",
		Files:   files,
		Steps:   []Step{{Tool: ToolScript, File: files[0].Name}},
	}
}

func TestReadFileAttachesFilesBesideTheRunFile(t *testing.T) {
	path := writeRunDir(t, `site: laptop
summary: List pods in three namespaces
files: [check.sh, ids.txt]
steps:
  - tool: script
    file: check.sh
`, map[string]string{"check.sh": readLoop, "ids.txt": "a\nb\n"})
	r, err := ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	cmds, err := r.Compose()
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	c := cmds[0]
	if !slices.Equal(c.Argv, []string{"bash", "check.sh"}) {
		t.Errorf("argv = %s", FormatArgv(c.Argv))
	}
	v := c.ScriptView()
	if v.File != "check.sh" || v.Text != readLoop {
		t.Errorf("script = %q %q; want check.sh in full", v.File, v.Text)
	}
	want := []FileInfo{{"check.sh", len(readLoop)}, {"ids.txt", 4}}
	if !slices.Equal(v.Files, want) {
		t.Errorf("files = %v; want %v", v.Files, want)
	}
	if (Step{Tool: ToolScript}).Grantable() {
		t.Error("a script step is grantable")
	}
}

func TestStageFilesPutsTheFilesInANewDirectory(t *testing.T) {
	dir, err := StageFiles(map[string][]byte{"check.sh": []byte(readLoop), "ids.txt": []byte("a\n")})
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"check.sh", "ids.txt"}) {
		t.Errorf("staged %v", names)
	}
	data, err := os.ReadFile(filepath.Join(dir, "check.sh"))
	if err != nil || string(data) != readLoop {
		t.Errorf("check.sh = %q, %v", data, err)
	}
}

func TestStageFilesNeverLetsOneFileReplaceAnother(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "check.sh")
	if err := writeNewFile(path, []byte("echo approved\n")); err != nil {
		t.Fatal(err)
	}
	if err := writeNewFile(path, []byte("echo other\n")); err == nil {
		t.Error("a second write to one path succeeded")
	}
	if data, _ := os.ReadFile(path); string(data) != "echo approved\n" {
		t.Errorf("check.sh = %q", data)
	}

	files := map[string][]byte{"check.sh": []byte("echo approved\n"), "CHECK.SH": []byte("echo other\n")}
	staged, err := StageFiles(files)
	if staged != "" {
		defer os.RemoveAll(staged)
	}
	if caseInsensitive(t) {
		if err == nil {
			t.Error("staged two names that are one file on this filesystem")
		}
		return
	}
	if err != nil {
		t.Errorf("stage on a case-sensitive filesystem: %v", err)
	}
}

func caseInsensitive(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(dir, "A"))
	return err == nil
}

func TestReadFileRefusesTooManyOrTooLargeFiles(t *testing.T) {
	files := map[string]string{}
	var list []string
	for i := range MaxFiles + 1 {
		name := "f" + string(rune('a'+i)) + ".txt"
		files[name] = "x"
		list = append(list, name)
	}
	files["fa.txt"] = "echo hi\n"
	path := writeRunDir(t, "site: laptop\nsummary: r\nfiles: ["+strings.Join(list, ", ")+"]\nsteps:\n  - tool: script\n    file: fa.txt\n", files)
	if _, err := ReadFile(path); err == nil || !strings.Contains(err.Error(), "6 files; the limit is 5") {
		t.Errorf("six files: err = %v", err)
	}

	big := strings.Repeat("x", FilesByteLimit/2)
	path = writeRunDir(t, "site: laptop\nsummary: r\nfiles: [a.sh, b.txt, c.txt]\nsteps:\n  - tool: script\n    file: a.sh\n",
		map[string]string{"a.sh": "echo hi\n", "b.txt": big, "c.txt": big})
	if _, err := ReadFile(path); err == nil || !strings.Contains(err.Error(), "the limit is 262144 (256 KB)") {
		t.Errorf("over 256 KB: err = %v", err)
	}

	path = writeRunDir(t, "site: laptop\nsummary: r\nfiles: [a.sh, missing.txt]\nsteps:\n  - tool: script\n    file: a.sh\n",
		map[string]string{"a.sh": "echo hi\n"})
	if _, err := ReadFile(path); err == nil || !strings.Contains(err.Error(), "attach missing.txt") {
		t.Errorf("a missing file: err = %v", err)
	}
}

func TestValidateScriptLimits(t *testing.T) {
	script := Attachment{Name: "check.sh", Data: []byte("echo hi\n")}
	six := []Attachment{script}
	for i := range MaxFiles {
		six = append(six, Attachment{Name: "f" + string(rune('a'+i)), Data: []byte("x")})
	}
	r := scriptRequest(six...)
	if _, err := r.Compose(); err == nil || !strings.Contains(err.Error(), "6 files; the limit is 5") {
		t.Errorf("six files: err = %v", err)
	}
	r = scriptRequest(six[:MaxFiles]...)
	if _, err := r.Compose(); err != nil {
		t.Errorf("five files: %v", err)
	}
	full := Attachment{Name: "data", Data: make([]byte, FilesByteLimit-len(script.Data))}
	r = scriptRequest(script, full)
	if _, err := r.Compose(); err != nil {
		t.Errorf("exactly 256 KB: %v", err)
	}
	full.Data = append(full.Data, 'x')
	r = scriptRequest(script, full)
	if _, err := r.Compose(); err == nil || !strings.Contains(err.Error(), "262145 bytes in total; the limit is 262144") {
		t.Errorf("one byte over 256 KB: err = %v", err)
	}
}

func TestComposeScriptRefuses(t *testing.T) {
	script := Attachment{Name: "check.sh", Data: []byte("echo hi\n")}
	tests := []struct {
		name   string
		change func(*Request)
		want   string
	}{
		{"a file that is not attached", func(r *Request) { r.Steps[0].File = "other.sh" }, `file "other.sh" is not attached`},
		{"no file", func(r *Request) { r.Steps[0].File = "" }, "file is required"},
		{"an empty script", func(r *Request) { r.Files[0].Data = nil }, "file check.sh is empty"},
		{"a script that is not text", func(r *Request) { r.Files[0].Data = []byte{0xff, 0xfe} }, "is not UTF-8 text"},
		{"an escape sequence", func(r *Request) { r.Files[0].Data = []byte("echo hi\x1b[2K\n") }, "contains a control character"},
		{"a carriage return", func(r *Request) { r.Files[0].Data = []byte("echo safe\rrm -rf x\n") }, "contains a control character"},
		{"site pci", func(r *Request) { r.Site = SitePCI }, "script steps run on site laptop or bastion, not pci"},
		{"site proxy", func(r *Request) { r.Site = SiteProxy }, "script steps run on site laptop or bastion, not proxy"},
		{"arguments", func(r *Request) { r.Steps[0].Args = Args{"x"} }, "args does not apply to script steps"},
		{"a target", func(r *Request) { r.Steps[0].Target = staging }, "target does not apply to script steps"},
		{"a method", func(r *Request) { r.Steps[0].Method = "POST" }, "method does not apply to script steps"},
		{"a file on an aws step", func(r *Request) {
			r.Steps = append(r.Steps, Step{Tool: ToolAWS, Target: staging, Args: Args{"eks", "list-clusters"}, File: "check.sh"})
		}, "step 2: file does not apply to aws steps"},
		{"files with no script step", func(r *Request) {
			r.Steps = []Step{{Tool: ToolAWS, Target: staging, Args: Args{"eks", "list-clusters"}}}
		}, "files are attached for script steps, and this run has none"},
		{"two files with one name", func(r *Request) { r.Files = append(r.Files, script) }, `files "check.sh" and "check.sh" have the same name apart from case`},
		{"two names that differ only in case", func(r *Request) {
			r.Files = append(r.Files, Attachment{Name: "CHECK.SH", Data: []byte("rm -rf ~\n")})
		}, `files "check.sh" and "CHECK.SH" have the same name apart from case`},
		{"a hidden file name", func(r *Request) { r.Files = append(r.Files, Attachment{Name: ".env"}) }, `file name ".env" must be`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := scriptRequest(Attachment{Name: script.Name, Data: slices.Clone(script.Data)})
			tt.change(&r)
			_, err := r.Compose()
			if err == nil {
				t.Fatal("valid; want an error")
			}
			if !errors.Is(err, validate.ErrInvalid) {
				t.Errorf("err = %v; want a validation error", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %q\nwant it to contain %q", err, tt.want)
			}
		})
	}
}

func TestParseRefusesAFilesEntryThatIsNotAPath(t *testing.T) {
	_, err := Parse([]byte("site: laptop\nsummary: r\nfiles: [{name: x}]\nsteps:\n  - tool: script\n    file: x\n"))
	if err == nil || !strings.Contains(err.Error(), "each entry in files is the path of a file") {
		t.Errorf("err = %v", err)
	}
}
