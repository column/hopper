package run

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/column/hopper/internal/validate"
)

const (
	MaxFiles       = 5
	FilesByteLimit = 256 << 10
	FileNameLimit  = 100
)

var fileNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Attachment is a file sent with a run, written beside a script step when
// it runs.
type Attachment struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
	path string
}

// UnmarshalYAML reads a run file's entry, which is the path of the file.
func (a *Attachment) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode || node.Value == "" {
		return validate.Errorf("line %d: each entry in files is the path of a file to attach", node.Line)
	}
	a.path, a.Name = node.Value, filepath.Base(node.Value)
	return nil
}

// ReadFile reads a run file and the files it attaches, whose paths are
// relative to it.
func ReadFile(path string) (*Request, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read run file: %w", err)
	}
	r, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if err := r.loadFiles(filepath.Dir(path)); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Request) loadFiles(dir string) error {
	if len(r.Files) > MaxFiles {
		return tooManyFiles(len(r.Files))
	}
	total := int64(0)
	for i := range r.Files {
		f := &r.Files[i]
		path := f.path
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		info, err := os.Stat(path)
		if err != nil {
			return validate.Errorf("attach %s: %s", f.path, err)
		}
		if !info.Mode().IsRegular() {
			return validate.Errorf("attach %s: not a regular file", f.path)
		}
		if total += info.Size(); total > FilesByteLimit {
			return filesTooLarge(total)
		}
		if f.Data, err = os.ReadFile(path); err != nil {
			return validate.Errorf("attach %s: %s", f.path, err)
		}
	}
	return nil
}

func tooManyFiles(n int) error {
	return validate.Errorf("%d files; the limit is %d", n, MaxFiles)
}

func filesTooLarge(total int64) error {
	return validate.Errorf("the files are %d bytes in total; the limit is %d (256 KB)", total, FilesByteLimit)
}

func (r *Request) validateFiles() error {
	if len(r.Files) > MaxFiles {
		return tooManyFiles(len(r.Files))
	}
	total := int64(0)
	// Names are compared without case: on macOS check.sh and CHECK.SH are one
	// file, and staging both would leave only one of them to run.
	seen := map[string]string{}
	for _, f := range r.Files {
		if len(f.Name) > FileNameLimit || !fileNamePattern.MatchString(f.Name) {
			return validate.Errorf("file name %q must be letters, digits, ., _ and -, starting with a letter or digit, at most %d bytes", f.Name, FileNameLimit)
		}
		folded := strings.ToLower(f.Name)
		if other, dup := seen[folded]; dup {
			return validate.Errorf("files %q and %q have the same name apart from case", other, f.Name)
		}
		seen[folded] = f.Name
		total += int64(len(f.Data))
	}
	if total > FilesByteLimit {
		return filesTooLarge(total)
	}
	hasScript := slices.ContainsFunc(r.Steps, func(s Step) bool { return s.Tool == ToolScript })
	if len(r.Files) > 0 && !hasScript {
		return validate.Errorf("files are attached for script steps, and this run has none")
	}
	return nil
}

func (r *Request) fileMap() map[string][]byte {
	files := make(map[string][]byte, len(r.Files))
	for _, f := range r.Files {
		files[f.Name] = f.Data
	}
	return files
}

// composeScript runs the step's file with bash, beside every file attached
// to the run. The file must be text that shows exactly as it runs.
func composeScript(
	site Site,
	s Step,
	files map[string][]byte,
) (Command, error) {
	if site != SiteLaptop && site != SiteBastion {
		return Command{}, validate.Errorf("script steps run on site laptop or bastion, not %s", site)
	}
	if err := s.onlyFields("file"); err != nil {
		return Command{}, err
	}
	if s.File == "" {
		return Command{}, validate.Errorf("file is required: the name of an attached file to run with bash")
	}
	text, ok := files[s.File]
	switch {
	case !ok:
		return Command{}, validate.Errorf("file %q is not attached; list it under files", s.File)
	case len(text) == 0:
		return Command{}, validate.Errorf("file %s is empty", s.File)
	case !utf8.Valid(text):
		return Command{}, validate.Errorf("file %s is not UTF-8 text, so it cannot be shown in full", s.File)
	case bytes.ContainsFunc(text, isHiddenControl):
		return Command{}, validate.Errorf("file %s contains a control character; only newlines and tabs are allowed, so what Ben reads is what runs", s.File)
	}
	return Command{Tool: ToolScript, Argv: []string{"bash", s.File}, Files: files}, nil
}

// StageFiles writes a script's files to a new directory for it to run in.
// The caller removes the directory.
func StageFiles(files map[string][]byte) (string, error) {
	dir, err := os.MkdirTemp("", "hopper-script-")
	if err != nil {
		return "", fmt.Errorf("create the script's directory: %w", err)
	}
	for name, data := range files {
		if err := writeNewFile(filepath.Join(dir, name), data); err != nil {
			os.RemoveAll(dir)
			return "", fmt.Errorf("write %s: %w", name, err)
		}
	}
	return dir, nil
}

// writeNewFile fails if the file exists, so two names that are one file on
// this filesystem stop the script rather than one replacing the other.
func writeNewFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// ScriptView is a script step as the card shows it: the whole script, and
// every file it runs beside.
type ScriptView struct {
	File  string     `json:"file"`
	Text  string     `json:"text"`
	Files []FileInfo `json:"files"`
}

type FileInfo struct {
	Name string `json:"name"`
	Size int    `json:"size"`
}

// ScriptView is how the card shows the step if it is a script step.
func (c Command) ScriptView() *ScriptView {
	if c.Tool != ToolScript || len(c.Argv) != 2 {
		return nil
	}
	v := &ScriptView{File: c.Argv[1], Text: string(c.Files[c.Argv[1]])}
	for name, data := range c.Files {
		v.Files = append(v.Files, FileInfo{Name: name, Size: len(data)})
	}
	slices.SortFunc(v.Files, func(a, b FileInfo) int { return strings.Compare(a.Name, b.Name) })
	return v
}
