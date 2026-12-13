package main

import (
	"bufio"
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type LockscreenManager struct {
	mu          sync.Mutex
	cfgStore    *ConfigStore
	client      *BookOrbitClient
	coverPath   string
	statePath   string
	fbinkPath   string
	running     bool
	stopCh      chan struct{}
	waitCmd     *exec.Cmd
	currentBook string
}

func NewLockscreenManager(cfgStore *ConfigStore, client *BookOrbitClient, dataDir, fbinkPath string) *LockscreenManager {
	return &LockscreenManager{
		cfgStore:  cfgStore,
		client:    client,
		coverPath: filepath.Join(dataDir, "lockscreen_cover.png"),
		statePath: "/tmp/bookorbit_blanket_orig",
		fbinkPath: fbinkPath,
	}
}

func (lm *LockscreenManager) resolveFbink() string {
	candidates := []string{
		lm.fbinkPath,
		"/var/local/bookorbit/fbink",
		"/mnt/us/bookorbit/bin/fbink",
		"/mnt/us/koreader/fbink",
		"fbink",
	}
	for _, p := range candidates {
		if p == "" {
			continue
		}
		if strings.Contains(p, "/") {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		} else if full, err := exec.LookPath(p); err == nil {
			return full
		}
	}
	return ""
}

func (lm *LockscreenManager) IsKindleEnv() bool {
	if _, err := exec.LookPath("lipc-wait-event"); err != nil {
		return false
	}
	if _, err := exec.LookPath("lipc-get-prop"); err != nil {
		return false
	}
	return lm.resolveFbink() != ""
}

func (lm *LockscreenManager) Status() map[string]any {
	lm.mu.Lock()
	defer lm.mu.Unlock()
	_, hasCover := os.Stat(lm.coverPath)
	return map[string]any{
		"enabled":     lm.cfgStore.Get().LockscreenCover,
		"supported":   lm.IsKindleEnv(),
		"active":      lm.running,
		"hasCover":    hasCover == nil,
		"currentBook": lm.cfgStore.Get().LockscreenBook,
	}
}

// FetchAndSaveCover downloads the full-resolution book cover and renders a crisp 1080x1440 grayscale PNG.
func (lm *LockscreenManager) FetchAndSaveCover(bookID int, title string) error {
	raw, err := lm.client.FetchFullCoverBytes(bookID)
	if err != nil || len(raw) == 0 {
		return fmt.Errorf("no se pudo descargar la portada completa: %v", err)
	}
	rendered, err := renderLockscreenPNG(raw, 1080, 1440)
	if err != nil {
		return fmt.Errorf("error procesando portada: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(lm.coverPath), 0755); err != nil {
		return err
	}
	tmp := lm.coverPath + ".tmp"
	if err := os.WriteFile(tmp, rendered, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, lm.coverPath); err != nil {
		return err
	}
	_, _ = lm.cfgStore.Mutate(func(cfg *Config) bool { cfg.LockscreenBook = title; return true })
	log.Printf("lockscreen cover updated for bookId=%d (%s)", bookID, title)
	return nil
}

// StartIfEnabled activates the Kindle sleep/wake listener if enabled in config.
func (lm *LockscreenManager) StartIfEnabled() {
	if lm.cfgStore.Get().LockscreenCover {
		_ = lm.Enable()
	}
}

func (lm *LockscreenManager) Enable() error {
	lm.mu.Lock()
	defer lm.mu.Unlock()

	if lm.running {
		return nil
	}
	if !lm.IsKindleEnv() {
		log.Printf("lockscreen: not on Kindle or fbink missing, skipping watcher")
		return nil
	}

	// Capture original Blanket screensaver modules before unloading
	if _, err := os.Stat(lm.statePath); err != nil {
		orig := detectBlanketModules()
		_ = os.WriteFile(lm.statePath, []byte(strings.Join(orig, " ")+"\n"), 0644)
	}
	unloadBlanketModules(lm.readSavedModules())

	stopCh := make(chan struct{})
	lm.stopCh = stopCh
	lm.running = true
	go lm.watchLoop(stopCh)
	log.Printf("lockscreen: watcher enabled (fbink=%s)", lm.resolveFbink())
	return nil
}

func (lm *LockscreenManager) Disable() {
	lm.mu.Lock()
	defer lm.mu.Unlock()

	if lm.running {
		close(lm.stopCh)
		if lm.waitCmd != nil && lm.waitCmd.Process != nil {
			_ = lm.waitCmd.Process.Kill()
		}
		lm.running = false
	}
	lm.restoreBlanketLocked()
	log.Printf("lockscreen: watcher disabled and stock screensaver restored")
}

func (lm *LockscreenManager) readSavedModules() []string {
	b, err := os.ReadFile(lm.statePath)
	if err != nil {
		return nil
	}
	fields := strings.Fields(string(b))
	var out []string
	for _, f := range fields {
		if f == "screensaver" || f == "ad_screensaver" {
			out = append(out, f)
		}
	}
	return out
}

func (lm *LockscreenManager) restoreBlanketLocked() {
	mods := lm.readSavedModules()
	for _, m := range mods {
		_ = exec.Command("lipc-set-prop", "com.lab126.blanket", "load", m).Run()
	}
	_ = os.Remove(lm.statePath)
}

func detectBlanketModules() []string {
	out, err := exec.Command("lipc-get-prop", "com.lab126.blanket", "load").Output()
	if err != nil {
		return nil
	}
	var res []string
	for _, tok := range strings.Fields(string(out)) {
		if tok == "screensaver" || tok == "ad_screensaver" {
			res = append(res, tok)
		}
	}
	return res
}

func unloadBlanketModules(mods []string) {
	for _, m := range mods {
		_ = exec.Command("lipc-set-prop", "com.lab126.blanket", "unload", m).Run()
	}
}

func (lm *LockscreenManager) watchLoop(stopCh chan struct{}) {
	for {
		select {
		case <-stopCh:
			return
		default:
		}

		cmd := exec.Command("lipc-wait-event", "-m", "com.lab126.powerd", "goingToScreenSaver,outOfScreenSaver")
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			time.Sleep(2 * time.Second)
			continue
		}
		if err := cmd.Start(); err != nil {
			time.Sleep(2 * time.Second)
			continue
		}

		lm.mu.Lock()
		lm.waitCmd = cmd
		lm.mu.Unlock()

		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := sc.Text()
			if strings.Contains(line, "goingToScreenSaver") {
				lm.drawCover()
			} else if strings.Contains(line, "outOfScreenSaver") {
				lm.refreshOnWake()
			}
		}
		_ = cmd.Wait()

		select {
		case <-stopCh:
			return
		case <-time.After(1 * time.Second):
		}
	}
}

func (lm *LockscreenManager) drawCover() {
	fbink := lm.resolveFbink()
	if fbink == "" {
		return
	}
	if _, err := os.Stat(lm.coverPath); err != nil {
		return
	}
	// Draw centered full-screen with flashing refresh so there is zero ghosting
	arg := fmt.Sprintf("file=%s,halign=center,valign=center,w=-1,h=-1", lm.coverPath)
	out, err := exec.Command(fbink, "-q", "-c", "-f", "-g", arg).CombinedOutput()
	if err != nil {
		log.Printf("lockscreen: fbink draw error: %v (%s)", err, strings.TrimSpace(string(out)))
	}
}

func (lm *LockscreenManager) refreshOnWake() {
	if fbink := lm.resolveFbink(); fbink != "" {
		_ = exec.Command(fbink, "-q", "-k", "-f", "-W", "GC16").Run()
	}
	cmd := exec.Command("xrefresh")
	cmd.Env = append(os.Environ(), "DISPLAY=:0")
	_ = cmd.Run()
}

// renderLockscreenPNG scales a book cover cleanly to a target portrait grayscale PNG (e.g. 1080x1440)
// without stretching: fills edge-to-edge when close to 3:4, or frames cleanly on white otherwise.
func renderLockscreenPNG(raw []byte, dstW, dstH int) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil, fmt.Errorf("imagen vacía")
	}

	dst := image.NewGray(image.Rect(0, 0, dstW, dstH))
	// Fill background crisp white
	for i := range dst.Pix {
		dst.Pix[i] = 255
	}

	srcRatio := float64(srcW) / float64(srcH)
	dstRatio := float64(dstW) / float64(dstH)

	// If cover aspect ratio is close to Kindle 3:4 portrait (within 22%), use cover-fill (minimal crop, gorgeous full bleed!)
	var scale float64
	if math.Abs(srcRatio-dstRatio)/dstRatio <= 0.22 {
		scale = math.Max(float64(dstW)/float64(srcW), float64(dstH)/float64(srcH))
	} else {
		// Otherwise preserve 100% of the cover with crisp margins
		scale = math.Min(float64(dstW-40)/float64(srcW), float64(dstH-40)/float64(srcH))
	}

	scaledW := int(math.Round(float64(srcW) * scale))
	scaledH := int(math.Round(float64(srcH) * scale))
	offX := (dstW - scaledW) / 2
	offY := (dstH - scaledH) / 2

	for y := 0; y < dstH; y++ {
		syF := float64(y-offY) / scale
		if syF < 0 || syF >= float64(srcH) {
			continue
		}
		sy := b.Min.Y + int(syF)
		for x := 0; x < dstW; x++ {
			sxF := float64(x-offX) / scale
			if sxF < 0 || sxF >= float64(srcW) {
				continue
			}
			sx := b.Min.X + int(sxF)
			r, g, bl, _ := img.At(sx, sy).RGBA()
			lum := uint8((299*(r>>8) + 587*(g>>8) + 114*(bl>>8)) / 1000)
			dst.SetGray(x, y, color.Gray{Y: lum})
		}
	}

	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
