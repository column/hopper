package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const configFile = "client.json"

var ErrNotPaired = errors.New("this laptop is not paired with a daemon")

// Config is where the laptop client finds the daemon and the token it pairs with.
type Config struct {
	URL   string `json:"url"`
	Token string `json:"token"`
	// PCIAllowlist lets a pci run whose every step is on the allow table
	// start without a card. Only Ben sets it, by editing the file.
	PCIAllowlist bool `json:"pci_allowlist,omitempty"`
}

func NewConfig(rawURL, token string) (Config, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return Config{}, fmt.Errorf("parse daemon url %q: %w", rawURL, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Config{}, fmt.Errorf("daemon url %q needs http:// or https:// and a host", rawURL)
	}
	if u.Path != "" && u.Path != "/" || u.RawQuery != "" {
		return Config{}, fmt.Errorf("daemon url %q has a path or query; give only scheme, host and port", rawURL)
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return Config{}, errors.New("the token is empty; get one with `hopper pair` on the daemon's machine")
	}
	return Config{URL: u.Scheme + "://" + u.Host, Token: token}, nil
}

func LoadConfig(home string) (Config, error) {
	path := filepath.Join(home, configFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, fmt.Errorf("%w (no %s)", ErrNotPaired, path)
	}
	if err != nil {
		return Config{}, fmt.Errorf("read %s: %w", path, err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("decode %s: %w", path, err)
	}
	valid, err := NewConfig(cfg.URL, cfg.Token)
	if err != nil {
		return Config{}, err
	}
	valid.PCIAllowlist = cfg.PCIAllowlist
	return valid, nil
}

func SaveConfig(home string, cfg Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("encode client config: %w", err)
	}
	return WritePrivateFile(filepath.Join(home, configFile), append(data, '\n'))
}

// WritePrivateFile writes a file only its owner can read, through a rename so
// a reader never sees it half written.
func WritePrivateFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("chmod %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("rename %s: %w", tmp, err)
	}
	return nil
}
