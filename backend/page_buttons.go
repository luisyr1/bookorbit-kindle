package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const pageButtonApp = "app.bookorbit.kindle"

var inputEventName = regexp.MustCompile(`^event[0-9]+$`)

// Restrict access to the dedicated GPIO button device, never touch, keyboard,
// arbitrary paths from HTTP or other input devices.
func findPageButtonDevice(sysInput, devInput string) string {
	entries, err := os.ReadDir(sysInput)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !inputEventName.MatchString(entry.Name()) {
			continue
		}
		name, err := os.ReadFile(filepath.Join(sysInput, entry.Name(), "device", "name"))
		if err == nil && strings.TrimSpace(string(name)) == "gpio-keys" {
			return filepath.Join(devInput, entry.Name())
		}
	}
	return ""
}

// ARM32 Linux input_event is 16 bytes, with type/code/value at offset 8.
// Ignore other buttons, releases and autorepeat. Never return raw key data.
func decodePageButton(event []byte) int {
	if len(event) != 16 || binary.LittleEndian.Uint16(event[8:10]) != 1 ||
		binary.LittleEndian.Uint32(event[12:16]) != 1 {
		return 0
	}
	switch binary.LittleEndian.Uint16(event[10:12]) {
	case 109: // KEY_PAGEDOWN
		return 1
	case 104: // KEY_PAGEUP
		return -1
	default:
		return 0
	}
}

func readPageButton(r io.Reader) (int, error) {
	var event [16]byte
	for {
		if _, err := io.ReadFull(r, event[:]); err != nil {
			return 0, err
		}
		if direction := decodePageButton(event[:]); direction != 0 {
			return direction, nil
		}
	}
}

func pageButtonForeground(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lipc-get-prop", "com.lab126.appmgrd", "activeApp").Output()
	if err != nil {
		return false
	}
	active := strings.TrimSpace(string(out))
	return active == pageButtonApp || active == "app://"+pageButtonApp
}

// The opt-in reader issues a bounded long poll only while a book is open.
// No EVIOCGRAB, no input injection, no background watcher and no disk log.
func (s *Server) handlePageButtons(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeErr(w, http.StatusMethodNotAllowed, "Método no permitido")
		return
	}
	unsupported := func() { writeJSON(w, 200, map[string]any{"supported": false}) }
	if runtime.GOOS != "linux" || runtime.GOARCH != "arm" || s.localSession == "" {
		unsupported()
		return
	}
	device := findPageButtonDevice("/sys/class/input", "/dev/input")
	if device == "" {
		unsupported()
		return
	}
	if !s.pageButtonMu.TryLock() {
		writeJSON(w, 200, map[string]any{"supported": true, "paused": true})
		return
	}
	defer s.pageButtonMu.Unlock()
	if !pageButtonForeground(r.Context()) {
		writeJSON(w, 200, map[string]any{"supported": true, "paused": true})
		return
	}
	stat, err := os.Stat(device)
	if err != nil || stat.Mode()&os.ModeCharDevice == 0 {
		unsupported()
		return
	}
	f, err := os.OpenFile(device, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		unsupported()
		return
	}
	defer f.Close()
	if err := f.SetReadDeadline(time.Now().Add(12 * time.Second)); err != nil {
		unsupported()
		return
	}
	stop := context.AfterFunc(r.Context(), func() { _ = f.Close() })
	defer stop()
	direction, err := readPageButton(f)
	if r.Context().Err() != nil {
		return
	}
	if err != nil && !errors.Is(err, os.ErrDeadlineExceeded) {
		unsupported()
		return
	}
	if direction != 0 && !pageButtonForeground(r.Context()) {
		direction = 0
	}
	writeJSON(w, 200, map[string]any{"supported": true, "direction": direction})
}
