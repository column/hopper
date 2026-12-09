package tailnet

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Record is a switch hopper made and has not undone yet. It is kept on disk
// so a hopper up that crashes on the tailnet it switched to undoes the
// switch when it starts again.
type Record struct {
	From Name      `json:"from"`
	To   Name      `json:"to"`
	At   time.Time `json:"at"`
}

func LoadRecord(path string) (*Record, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	return &r, nil
}

func SaveRecord(path string, r Record) error {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("encode switch record: %w", err)
	}
	return writeFile(path, append(data, '\n'))
}

func ClearRecord(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("rename %s: %w", tmp, err)
	}
	return nil
}

// Mode is whether hopper asks Ben before it switches away from the main
// tailnet, or switches by itself.
type Mode string

const (
	ModeAsk  Mode = "ask"
	ModeAuto Mode = "auto"
)

type settings struct {
	Switch Mode `json:"tailnet_switch"`
}

// LoadMode reads the setting, which is to ask until Ben chooses otherwise.
func LoadMode(path string) (Mode, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ModeAsk, nil
	}
	if err != nil {
		return ModeAsk, fmt.Errorf("read %s: %w", path, err)
	}
	var s settings
	if err := json.Unmarshal(data, &s); err != nil {
		return ModeAsk, fmt.Errorf("decode %s: %w", path, err)
	}
	if s.Switch != ModeAuto {
		return ModeAsk, nil
	}
	return ModeAuto, nil
}

func SaveMode(path string, mode Mode) error {
	if mode != ModeAsk && mode != ModeAuto {
		return fmt.Errorf("tailnet switch mode %q: use %s or %s", mode, ModeAsk, ModeAuto)
	}
	data, err := json.MarshalIndent(settings{Switch: mode}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	return writeFile(path, append(data, '\n'))
}
