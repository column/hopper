package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const pageFile = "page.json"

// Page is what lets the page outlive a restart of hopper up: the port it was
// served on and the key its cookie holds. A window left open on the page
// reconnects to the next hopper up when both stay the same.
type Page struct {
	Port int    `json:"port"`
	Key  string `json:"key"`
}

// LoadPage returns the last hopper up's page, or a zero Page if there was none.
func LoadPage(home string) (Page, error) {
	path := filepath.Join(home, pageFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Page{}, nil
	}
	if err != nil {
		return Page{}, fmt.Errorf("read %s: %w", path, err)
	}
	var p Page
	if err := json.Unmarshal(data, &p); err != nil {
		return Page{}, fmt.Errorf("decode %s: %w", path, err)
	}
	return p, nil
}

// SavePage keeps the page's port and key for the next hopper up, readable by
// its owner only: the key opens the page's API.
func SavePage(home string, p Page) error {
	data, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("encode %s: %w", pageFile, err)
	}
	return WritePrivateFile(filepath.Join(home, pageFile), append(data, '\n'))
}
