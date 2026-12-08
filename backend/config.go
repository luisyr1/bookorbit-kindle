package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

type ReaderPrefs struct {
	FontFamily string  `json:"fontFamily"` // "serif", "sans", "publisher"
	FontSize   int     `json:"fontSize"`   // px, e.g. 22
	LineHeight float64 `json:"lineHeight"` // e.g. 1.6
	MarginX    int     `json:"marginX"`    // px
	MarginY    int     `json:"marginY"`    // px
	PdfCrop    bool    `json:"pdfCrop"`    // auto-crop white margins
	PdfDpi     int     `json:"pdfDpi"`     // render DPI (default 170)
	PdfZoom    int     `json:"pdfZoom"`    // 100 = fit page, 130 = zoom
	ViewMode   string  `json:"viewMode"`   // "grid" or "list"
}

type Config struct {
	ServerURL       string      `json:"serverUrl"`
	AuthMode        string      `json:"authMode"` // "apikey" or "password"
	APIKey          string      `json:"apiKey"`
	Username        string      `json:"username"`
	AccessToken     string      `json:"accessToken"`
	RefreshToken    string      `json:"refreshToken"`
	DeviceLabel     string      `json:"deviceLabel"`
	LockscreenCover bool        `json:"lockscreenCover"`
	LockscreenBook  string      `json:"lockscreenBook,omitempty"`
	Reader          ReaderPrefs `json:"reader"`
}

func defaultConfig() Config {
	return Config{
		ServerURL:   "",
		AuthMode:    "password",
		DeviceLabel: "Kindle",
		Reader: ReaderPrefs{
			FontFamily: "serif",
			FontSize:   40,
			LineHeight: 1.58,
			MarginX:    56,
			MarginY:    40,
			PdfCrop:    true,
			PdfDpi:     170,
			PdfZoom:    100,
			ViewMode:   "grid",
		},
	}
}

type ConfigStore struct {
	mu   sync.RWMutex
	path string
	cfg  Config
}

func NewConfigStore(dataDir string) *ConfigStore {
	cs := &ConfigStore{
		path: filepath.Join(dataDir, "config.json"),
		cfg:  defaultConfig(),
	}
	cs.load()
	return cs
}

func (cs *ConfigStore) load() {
	b, err := os.ReadFile(cs.path)
	if err != nil {
		_ = cs.Save(cs.cfg)
		return
	}
	c := defaultConfig()
	if err := json.Unmarshal(b, &c); err == nil {
		c.ServerURL = normalizeServerURL(c.ServerURL)
		if c.Reader.FontSize < 24 || c.Reader.FontSize > 76 {
			c.Reader.FontSize = 40
		}
		if c.Reader.LineHeight < 1.0 || c.Reader.LineHeight > 2.5 {
			c.Reader.LineHeight = 1.6
		}
		if c.Reader.PdfDpi < 96 || c.Reader.PdfDpi > 300 {
			c.Reader.PdfDpi = 170
		}
		if c.Reader.PdfZoom < 80 || c.Reader.PdfZoom > 250 {
			c.Reader.PdfZoom = 100
		}
		if c.Reader.ViewMode != "list" {
			c.Reader.ViewMode = "grid"
		}
		if c.DeviceLabel == "" {
			c.DeviceLabel = "Kindle"
		}
		cs.cfg = c
	}
}

func (cs *ConfigStore) Get() Config {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	return cs.cfg
}

func (cs *ConfigStore) Save(c Config) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	c.ServerURL = normalizeServerURL(c.ServerURL)
	if c.DeviceLabel == "" {
		c.DeviceLabel = "Kindle"
	}
	cs.cfg = c
	return atomicWriteJSON(cs.path, cs.cfg)
}

func (cs *ConfigStore) UpdateReader(r ReaderPrefs) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if r.FontSize < 24 {
		r.FontSize = 24
	}
	if r.FontSize > 76 {
		r.FontSize = 76
	}
	if r.LineHeight < 1.1 {
		r.LineHeight = 1.1
	}
	if r.LineHeight > 2.4 {
		r.LineHeight = 2.4
	}
	if r.PdfDpi < 100 {
		r.PdfDpi = 100
	}
	if r.PdfDpi > 260 {
		r.PdfDpi = 260
	}
	if r.PdfZoom < 80 {
		r.PdfZoom = 80
	}
	if r.PdfZoom > 250 {
		r.PdfZoom = 250
	}
	cs.cfg.Reader = r
	return atomicWriteJSON(cs.path, cs.cfg)
}

func normalizeServerURL(u string) string {
	u = strings.TrimSpace(u)
	u = strings.TrimRight(u, "/")
	if u != "" && !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		u = "https://" + u
	}
	return u
}

func atomicWriteJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
