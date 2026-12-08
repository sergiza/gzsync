package app

// kitty graphics via Unicode placeholders, so images live in the panel text:
// https://sw.kovidgoyal.net/kitty/graphics-protocol/#unicode-placeholders

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"math/rand/v2"
	"os"
	"path"
	"strings"
	"sync"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/kitty"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const maxImage = 64 << 20

var (
	imagesOn = detectImages()
	imgMu    sync.Mutex
	imgNext  = uint32(rand.IntN(1<<23)) + 1 // 24-bit ids (sent as fg color), random to avoid clashes
	imgSent  []uint32
)

// $GZSYNC_IMAGES=0/1 forces it
func detectImages() bool {
	switch os.Getenv("GZSYNC_IMAGES") {
	case "0":
		return false
	case "1":
		return true
	}
	t := os.Getenv("TERM")
	return os.Getenv("KITTY_WINDOW_ID") != "" || strings.Contains(t, "kitty") || strings.Contains(t, "ghostty")
}

func isImage(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp":
		return true
	}
	return false
}

// fitCells assumes cells are twice as tall as wide
func fitCells(w, h, maxC, maxR int) (int, int) {
	if w <= 0 || h <= 0 || maxC <= 0 || maxR <= 0 {
		return 0, 0
	}
	c := maxC
	r := (c*h + w) / (2 * w)
	if r > maxR {
		r = maxR
		c = (2*r*w + h/2) / h
	}
	return max(1, min(c, maxC)), max(1, r)
}

func showImage(data []byte, maxC, maxR int) ([]string, error) {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	c, r := fitCells(b.Dx(), b.Dy(), maxC, maxR)
	if c == 0 {
		return nil, fmt.Errorf("no room")
	}
	// ~10×20 px per cell is plenty and keeps ssh fast
	pw, ph := min(b.Dx(), c*10), min(b.Dy(), r*20)
	dst := image.NewRGBA(image.Rect(0, 0, pw, ph))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, b, draw.Src, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}

	imgMu.Lock()
	id := imgNext
	imgNext++
	imgSent = append(imgSent, id)
	imgMu.Unlock()

	// one write, so the TUI's output can't land in the middle
	enc := base64.StdEncoding.EncodeToString(buf.Bytes())
	var out strings.Builder
	for i := 0; i < len(enc); i += kitty.MaxChunkSize {
		end := min(i+kitty.MaxChunkSize, len(enc))
		more := 0
		if end < len(enc) {
			more = 1
		}
		if i == 0 {
			fmt.Fprintf(&out, "\x1b_Ga=T,U=1,f=100,t=d,q=2,i=%d,c=%d,r=%d,m=%d;%s\x1b\\", id, c, r, more, enc[i:end])
		} else {
			fmt.Fprintf(&out, "\x1b_Gm=%d;%s\x1b\\", more, enc[i:end])
		}
	}
	if _, err := os.Stdout.WriteString(out.String()); err != nil {
		return nil, err
	}

	// diacritics give row/column; later cells in a row inherit the next column
	fg := fmt.Sprintf("\x1b[38;2;%d;%d;%dm", id>>16&255, id>>8&255, id&255)
	lines := make([]string, r)
	for y := range r {
		lines[y] = fg + string([]rune{kitty.Placeholder, kitty.Diacritic(y), kitty.Diacritic(0)}) +
			strings.Repeat(string(kitty.Placeholder), c-1) + "\x1b[39m"
	}
	return lines, nil
}

func freeImages() {
	imgMu.Lock()
	defer imgMu.Unlock()
	var out strings.Builder
	for _, id := range imgSent {
		fmt.Fprintf(&out, "\x1b_Ga=d,d=I,q=2,i=%d\x1b\\", id)
	}
	if out.Len() > 0 {
		os.Stdout.WriteString(out.String())
	}
	imgSent = nil
}

func imagePanel(lb, rb []byte, hasL, hasR bool, width, height int) string {
	type side struct {
		label string
		data  []byte
	}
	var sides []side
	if hasL {
		sides = append(sides, side{"LOCAL", lb})
	}
	if hasR {
		sides = append(sides, side{"REMOTE", rb})
	}
	if len(sides) == 0 {
		return ""
	}
	gap := 2
	colW := (width - gap*(len(sides)-1)) / len(sides)
	cols := make([][]string, len(sides))
	rows := 0
	for i, s := range sides {
		lines, err := showImage(s.data, colW, height-1)
		if err != nil {
			lines = []string{red.Render(err.Error())}
		}
		label := cyan.Render(s.label)
		if s.label == "REMOTE" {
			label = magenta.Render(s.label)
		}
		cols[i] = append([]string{label}, lines...)
		rows = max(rows, len(cols[i]))
	}
	var sb strings.Builder
	for y := range rows {
		for i, col := range cols {
			cell := ""
			if y < len(col) {
				cell = col[y]
			}
			if i < len(cols)-1 {
				cell += strings.Repeat(" ", max(0, colW+gap-ansi.StringWidth(cell)))
			}
			sb.WriteString(cell)
		}
		sb.WriteString("\n")
	}
	return sb.String()
}
