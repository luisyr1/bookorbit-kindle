package main

import (
	"bytes"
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
	renderLock sync.Mutex
}

func NewPdfManager(cacheDir, mupdfDir string) *PdfManager {
	return &PdfManager{
		cacheDir:  filepath.Join(cacheDir, "pdf"),
		mupdfDir:  mupdfDir,
		metaCache: map[int]*PdfMeta{},
	}
}

func (pm *PdfManager) mutoolCmd(args ...string) *exec.Cmd {
	if pm.mupdfDir != "" {
		ld := filepath.Join(pm.mupdfDir, "ld-musl-armhf.so.1")
		bin := filepath.Join(pm.mupdfDir, "mutool")
		if _, err := os.Stat(ld); err == nil {
			fullArgs := append([]string{"--library-path", pm.mupdfDir, bin}, args...)
			return exec.Command(ld, fullArgs...)
		}
		if _, err := os.Stat(bin); err == nil {
			return exec.Command(bin, args...)
		}
	}
	return exec.Command("mutool", args...)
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

	// 1. Page count via mutool info
	out, err := pm.mutoolCmd("info", pdfPath).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("mutool info falló: %v (%s)", err, strings.TrimSpace(string(out)))
	}
	pageCount := 0
	if m := pagesLineRe.FindSubmatch(out); len(m) > 1 {
		pageCount, _ = strconv.Atoi(string(m[1]))
	}
	if pageCount <= 0 {
		// Fallback: mutool show trailer/Root/Pages/Count
		out2, err2 := pm.mutoolCmd("show", pdfPath, "trailer/Root/Pages/Count").Output()
		if err2 == nil {
			pageCount, _ = strconv.Atoi(strings.TrimSpace(string(out2)))
		}
	}
	if pageCount <= 0 {
		return nil, fmt.Errorf("no se pudo determinar el número de páginas del PDF")
	}

	// 2. Outline / TOC via mutool show outline (best effort)
	var toc []PdfTOCItem
	if outO, errO := pm.mutoolCmd("show", pdfPath, "outline").Output(); errO == nil {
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
	if page < 1 {
		page = 1
	}
	if dpi < 96 {
		dpi = 96
	}
	if dpi > 260 {
		dpi = 260
	}

	outPath := pm.pageCachePath(fileID, page, dpi, crop)
	if b, err := os.ReadFile(outPath); err == nil && len(b) > 0 {
		go pm.prefetchNeighbors(fileID, pdfPath, page, dpi, crop)
		return b, nil
	}

	b, err := pm.renderOne(fileID, pdfPath, page, dpi, crop, outPath)
	if err != nil {
		return nil, err
	}
	go pm.prefetchNeighbors(fileID, pdfPath, page, dpi, crop)
	return b, nil
}

func (pm *PdfManager) renderOne(fileID int, pdfPath string, page, dpi int, crop bool, outPath string) ([]byte, error) {
	pm.renderLock.Lock()
	defer pm.renderLock.Unlock()

	if b, err := os.ReadFile(outPath); err == nil && len(b) > 0 {
		return b, nil
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
		return nil, err
	}

	rawTmp := outPath + ".raw.png"
	defer os.Remove(rawTmp)

	cmd := pm.mutoolCmd(
		"draw",
		"-q",
		"-r", strconv.Itoa(dpi),
		"-c", "gray",
		"-o", rawTmp,
		pdfPath,
		strconv.Itoa(page),
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("mutool draw pág %d falló: %v (%s)", page, err, strings.TrimSpace(string(out)))
	}

	rawBytes, err := os.ReadFile(rawTmp)
	if err != nil {
		return nil, err
	}

	finalBytes := rawBytes
	if crop {
		if cropped, err := autoCropGrayscalePNG(rawBytes); err == nil && len(cropped) > 0 {
			finalBytes = cropped
		}
	}

	tmpFinal := outPath + ".tmp"
	if err := os.WriteFile(tmpFinal, finalBytes, 0644); err == nil {
		_ = os.Rename(tmpFinal, outPath)
	}
	pm.pruneDir(filepath.Dir(outPath), 24)
	return finalBytes, nil
}

func (pm *PdfManager) prefetchNeighbors(fileID int, pdfPath string, page, dpi int, crop bool) {
	meta, err := pm.GetMeta(fileID, pdfPath)
	if err != nil {
		return
	}
	for _, p := range []int{page + 1, page + 2, page - 1} {
		if p < 1 || p > meta.PageCount {
			continue
		}
		outPath := pm.pageCachePath(fileID, p, dpi, crop)
		if _, err := os.Stat(outPath); err == nil {
			continue
		}
		_, _ = pm.renderOne(fileID, pdfPath, p, dpi, crop, outPath)
	}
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
