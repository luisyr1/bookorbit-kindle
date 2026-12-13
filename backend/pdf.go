package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type PdfTOCItem struct {
	Title string `json:"title"`
	Page  int    `json:"page"` // 1-based
	Level int    `json:"level"`
}

type PdfMeta struct {
	FileID    int          `json:"fileId"`
	PageCount int          `json:"pageCount"`
	TOC       []PdfTOCItem `json:"toc"`
}

type PdfManager struct {
	cacheDir   string
	mupdfDir   string // optional isolated musl mupdf bundle dir on Kindle
	mu         sync.Mutex
	metaCache  map[int]*PdfMeta
	renderSlot chan struct{}

	scheduleMu      sync.Mutex
	visibleRequests int
	generation      uint64
	pending         *pdfPrefetch
	prefetchRunning bool
	prefetchCancel  context.CancelFunc
	commandTimeout  time.Duration
}

type pdfPrefetch struct {
	fileID, page, dpi, pageCount int
	path                         string
	crop                         bool
}

func NewPdfManager(cacheDir, mupdfDir string) *PdfManager {
	return &PdfManager{
		cacheDir:       filepath.Join(cacheDir, "pdf"),
		mupdfDir:       mupdfDir,
		metaCache:      map[int]*PdfMeta{},
		renderSlot:     make(chan struct{}, 1),
		commandTimeout: 15 * time.Second,
	}
}

func (pm *PdfManager) mutoolCmd(ctx context.Context, args ...string) *exec.Cmd {
	var cmd *exec.Cmd
	if pm.mupdfDir != "" {
		ld := filepath.Join(pm.mupdfDir, "ld-musl-armhf.so.1")
		bin := filepath.Join(pm.mupdfDir, "mutool")
		if _, err := os.Stat(ld); err == nil {
			fullArgs := append([]string{"--library-path", pm.mupdfDir, bin}, args...)
			cmd = exec.CommandContext(ctx, ld, fullArgs...)
		}
		if _, err := os.Stat(bin); err == nil && cmd == nil {
			cmd = exec.CommandContext(ctx, bin, args...)
		}
	}
	if cmd == nil {
		cmd = exec.CommandContext(ctx, "mutool", args...)
	}
	cmd.WaitDelay = 250 * time.Millisecond
	return cmd
}

var pagesLineRe = regexp.MustCompile(`(?m)^Pages:\s*(\d+)`)
var outlineLineRe = regexp.MustCompile(`^(\t*)"([^"]*)"\s+#page=(\d+)`)

func (pm *PdfManager) GetMeta(fileID int, pdfPath string) (*PdfMeta, error) {
	pm.mu.Lock()
	if m, ok := pm.metaCache[fileID]; ok {
		pm.mu.Unlock()
		return m, nil
	}
	pm.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), pm.commandTimeout)
	defer cancel()
	// 1. Page count via mutool info
	out, err := pm.mutoolCmd(ctx, "info", pdfPath).CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("mutool info: %w", ctx.Err())
		}
		return nil, fmt.Errorf("mutool info falló: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	pageCount := 0
	if m := pagesLineRe.FindSubmatch(out); len(m) > 1 {
		pageCount, _ = strconv.Atoi(string(m[1]))
	}
	if pageCount <= 0 {
		// Fallback: mutool show trailer/Root/Pages/Count
		out2, err2 := pm.mutoolCmd(ctx, "show", pdfPath, "trailer/Root/Pages/Count").Output()
		if err2 == nil {
			pageCount, _ = strconv.Atoi(strings.TrimSpace(string(out2)))
		}
	}
	if pageCount <= 0 {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("mutool show: %w", ctx.Err())
		}
		return nil, fmt.Errorf("no se pudo determinar el número de páginas del PDF")
	}

	// 2. Outline / TOC via mutool show outline (best effort)
	var toc []PdfTOCItem
	if outO, errO := pm.mutoolCmd(ctx, "show", pdfPath, "outline").Output(); errO == nil {
		for _, line := range strings.Split(string(outO), "\n") {
			line = strings.TrimRight(line, "\r")
			if m := outlineLineRe.FindStringSubmatch(line); len(m) >= 4 {
				pg, _ := strconv.Atoi(m[3])
				if pg >= 1 && pg <= pageCount {
					toc = append(toc, PdfTOCItem{
						Title: m[2],
						Page:  pg,
						Level: len(m[1]),
					})
				}
			}
		}
	}

	meta := &PdfMeta{
		FileID:    fileID,
		PageCount: pageCount,
		TOC:       toc,
	}
	pm.mu.Lock()
	pm.metaCache[fileID] = meta
	pm.mu.Unlock()
	return meta, nil
}

func (pm *PdfManager) pageCachePath(fileID, page, dpi int, crop bool) string {
	cropTag := "raw"
	if crop {
		cropTag = "crop"
	}
	return filepath.Join(pm.cacheDir, fmt.Sprintf("%d", fileID), fmt.Sprintf("p%d_%d_%s.png", page, dpi, cropTag))
}

func (pm *PdfManager) RenderPage(fileID int, pdfPath string, page, dpi int, crop bool) ([]byte, error) {
	return pm.renderPageContext(context.Background(), fileID, pdfPath, page, dpi, crop)
}

func (pm *PdfManager) renderPageContext(ctx context.Context, fileID int, pdfPath string, page, dpi int, crop bool) ([]byte, error) {
	if page < 1 {
		page = 1
	}
	if dpi < 96 {
		dpi = 96
	}
	if dpi > 260 {
		dpi = 260
	}

	generation := pm.beginVisibleRender()
	rendered := false
	defer func() {
		pm.endVisibleRender(generation, rendered && ctx.Err() == nil, pdfPrefetch{
			fileID: fileID, path: pdfPath, page: page, dpi: dpi, crop: crop,
		})
	}()

	outPath := pm.pageCachePath(fileID, page, dpi, crop)
	if b, err := os.ReadFile(outPath); err == nil && len(b) > 0 {
		rendered = true
		return b, nil
	}
	select {
	case pm.renderSlot <- struct{}{}:
		defer func() { <-pm.renderSlot }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	b, err := pm.renderOne(ctx, pdfPath, page, dpi, crop, outPath)
	rendered = err == nil
	return b, err
}

func (pm *PdfManager) beginVisibleRender() uint64 {
	pm.scheduleMu.Lock()
	defer pm.scheduleMu.Unlock()
	pm.visibleRequests++
	pm.generation++
	pm.pending = nil
	if pm.prefetchCancel != nil {
		pm.prefetchCancel()
	}
	return pm.generation
}

func (pm *PdfManager) endVisibleRender(generation uint64, rendered bool, job pdfPrefetch) {
	// La precarga no debe lanzar consultas de metadatos: la UI ya los solicita
	// al abrir el libro y, si aún no existen, se omite la precarga.
	pm.mu.Lock()
	if meta := pm.metaCache[job.fileID]; meta != nil {
		job.pageCount = meta.PageCount
	}
	pm.mu.Unlock()

	pm.scheduleMu.Lock()
	defer pm.scheduleMu.Unlock()
	pm.visibleRequests--
	if generation == pm.generation && rendered && job.pageCount > 0 {
		pm.pending = &job
	}
	if pm.visibleRequests == 0 && pm.pending != nil && !pm.prefetchRunning {
		pm.prefetchRunning = true
		go pm.runPrefetch()
	}
}

func (pm *PdfManager) runPrefetch() {
	for {
		pm.scheduleMu.Lock()
		if pm.visibleRequests > 0 || pm.pending == nil {
			pm.prefetchRunning = false
			pm.scheduleMu.Unlock()
			return
		}
		job := *pm.pending
		pm.pending = nil
		ctx, cancel := context.WithCancel(context.Background())
		pm.prefetchCancel = cancel
		pm.scheduleMu.Unlock()

		// Un solo trabajador y como máximo dos páginas especulativas por
		// posición. Una petición visible cancela también la espera por turno.
		for _, page := range []int{job.page + 1, job.page - 1} {
			if ctx.Err() != nil {
				break
			}
			if page < 1 || page > job.pageCount {
				continue
			}
			select {
			case pm.renderSlot <- struct{}{}:
				if ctx.Err() == nil {
					outPath := pm.pageCachePath(job.fileID, page, job.dpi, job.crop)
					_, _ = pm.renderOne(ctx, job.path, page, job.dpi, job.crop, outPath)
				}
				<-pm.renderSlot
			case <-ctx.Done():
			}
		}
		cancel()
		pm.scheduleMu.Lock()
		pm.prefetchCancel = nil
		pm.scheduleMu.Unlock()
	}
}

// renderOne se ejecuta con el turno de renderizado reservado por el llamante.
func (pm *PdfManager) renderOne(parent context.Context, pdfPath string, page, dpi int, crop bool, outPath string) ([]byte, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}

	if b, err := os.ReadFile(outPath); err == nil && len(b) > 0 {
		return b, nil
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
		return nil, err
	}

	rawTmp := outPath + ".raw.png"
	defer os.Remove(rawTmp)

	ctx, cancel := context.WithTimeout(parent, pm.commandTimeout)
	defer cancel()
	cmd := pm.mutoolCmd(ctx,
		"draw",
		"-q",
		"-r", strconv.Itoa(dpi),
		"-c", "gray",
		"-o", rawTmp,
		pdfPath,
		strconv.Itoa(page),
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("mutool draw pág %d: %w", page, ctx.Err())
		}
		return nil, fmt.Errorf("mutool draw pág %d falló: %v (%s)", page, err, strings.TrimSpace(string(out)))
	}

	rawBytes, err := os.ReadFile(rawTmp)
	if err != nil {
		return nil, err
	}

	finalBytes := rawBytes
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if crop {
		if cropped, err := autoCropGrayscalePNGContext(parent, rawBytes); err == nil && len(cropped) > 0 {
			finalBytes = cropped
		}
	}
	if err := parent.Err(); err != nil {
		return nil, err
	}

	tmpFinal := outPath + ".tmp"
	if err := os.WriteFile(tmpFinal, finalBytes, 0644); err == nil {
		_ = os.Rename(tmpFinal, outPath)
	}
	pm.pruneDir(filepath.Dir(outPath), 24)
	return finalBytes, nil
}

func (pm *PdfManager) pruneDir(dir string, maxFiles int) {
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) <= maxFiles {
		return
	}
	type fi struct {
		name string
		mod  int64
	}
	list := make([]fi, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".png") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		list = append(list, fi{name: e.Name(), mod: info.ModTime().UnixNano()})
	}
	if len(list) <= maxFiles {
		return
	}
	// Simple insertion sort oldest first
	for i := 1; i < len(list); i++ {
		for j := i; j > 0 && list[j].mod < list[j-1].mod; j-- {
			list[j], list[j-1] = list[j-1], list[j]
		}
	}
	for i := 0; i < len(list)-maxFiles; i++ {
		_ = os.Remove(filepath.Join(dir, list[i].name))
	}
}

// autoCropGrayscalePNG trims excess white margins around a rendered PDF page while keeping a 2% pad.
func autoCropGrayscalePNG(raw []byte) ([]byte, error) {
	return autoCropGrayscalePNGContext(context.Background(), raw)
}

func autoCropGrayscalePNGContext(ctx context.Context, raw []byte) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 100 || h < 100 {
		return raw, nil
	}

	const thresh = 242 // luminance below this is considered content
	minX, minY, maxX, maxY := w, h, -1, -1

	// Sample every 2 pixels for speed on ARMv7
	for y := b.Min.Y; y < b.Max.Y; y += 2 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for x := b.Min.X; x < b.Max.X; x += 2 {
			r, g, bl, _ := img.At(x, y).RGBA()
			lum := (299*(r>>8) + 587*(g>>8) + 114*(bl>>8)) / 1000
			if lum < thresh {
				rx, ry := x-b.Min.X, y-b.Min.Y
				if rx < minX {
					minX = rx
				}
				if rx > maxX {
					maxX = rx
				}
				if ry < minY {
					minY = ry
				}
				if ry > maxY {
					maxY = ry
				}
			}
		}
	}

	if maxX <= minX || maxY <= minY {
		return raw, nil
	}
	padX := w / 40
	padY := h / 45
	minX = max(0, minX-padX)
	minY = max(0, minY-padY)
	maxX = min(w, maxX+padX)
	maxY = min(h, maxY+padY)

	// Only crop if we're actually trimming a meaningful margin (> 5%)
	cw, ch := maxX-minX, maxY-minY
	if cw > w*95/100 && ch > h*95/100 {
		return raw, nil
	}

	dst := image.NewGray(image.Rect(0, 0, cw, ch))
	for y := 0; y < ch; y++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for x := 0; x < cw; x++ {
			dst.Set(x, y, img.At(b.Min.X+minX+x, b.Min.Y+minY+y))
		}
	}
	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
