package app

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const maxPreview = 2 << 20

func human(n int64) string {
	const u = 1024
	if n < u {
		return fmt.Sprintf("%dB", n)
	}
	div, exp := int64(u), 0
	for m := n / u; m >= u; m /= u {
		div *= u
		exp++
	}
	return fmt.Sprintf("%.1f%c", float64(n)/float64(div), "KMGTPE"[exp])
}

func entryLine(label, host string, e *Entry, newer bool) string {
	s := fmt.Sprintf("%-7s ", label)
	if e == nil {
		s += fmt.Sprintf("%-29s", "— not there —")
	} else {
		s += fmt.Sprintf("%8s  %s", human(e.Size), time.Unix(e.Mtime, 0).Format("2006-01-02 15:04:05"))
	}
	s += "  " + dim.Render(host)
	if newer {
		s += "  " + yellow.Render("newer")
	}
	return s
}

func isBinary(b []byte) bool {
	if len(b) > 8000 {
		b = b[:8000]
	}
	return bytes.IndexByte(b, 0) >= 0
}

func buildPreview(b Backup, it Item, width, height int) (string, []job) {
	var sb strings.Builder
	sb.WriteString(bold.Render(wrapPath(it.Path, width)) + "\n\n")
	sb.WriteString(entryLine("local", b.Src.Host, it.L, it.Newer() == Local) + "\n")
	sb.WriteString(entryLine("remote", b.Dst.Host, it.R, it.Newer() == Remote) + "\n")
	if it.L != nil && it.R != nil && it.Newer() == None {
		sb.WriteString(red.Render("same date, different size — pick a side yourself") + "\n")
	}
	sb.WriteString("\n")

	kind := mediaKind(it.Path)
	big := (it.L != nil && it.L.Size > maxPreview) || (it.R != nil && it.R.Size > maxPreview)
	var jobs []job
	if it.L != nil && it.R != nil && it.L.Size == it.R.Size && (kind != "" || (big && !isImage(it.Path))) {
		sb.WriteString(hashMarker + "\n")
		jobs = append(jobs, job{hashMarker, func() string { return contentLine(b, it.Path) }})
	}
	room := func() int { return height - strings.Count(sb.String(), "\n") }
	with := func(s string, more []job) (string, []job) { return sb.String() + s, append(jobs, more...) }
	switch {
	case imagesOn && isImage(it.Path):
		return sb.String() + imagePreview(b, it, width, room()), jobs
	case kind == "pdf":
		return with(pdfPreview(b, it, width, room()))
	case kind != "":
		return with(mediaPreview(b, it, kind, width, room()))
	case big:
		return sb.String() + typeLines(b, it), jobs
	}
	var lb, rb []byte
	var err error
	if it.L != nil {
		if lb, err = b.Src.Read(it.Path); err != nil {
			return sb.String() + red.Render(err.Error()), nil
		}
	}
	if it.R != nil {
		if rb, err = b.Dst.Read(it.Path); err != nil {
			return sb.String() + red.Render(err.Error()), nil
		}
	}
	switch {
	case it.L != nil && it.R != nil && bytes.Equal(lb, rb):
		sb.WriteString(green.Render("✓ same content — only the date differs"))
	case isBinary(lb) || isBinary(rb):
		if it.L != nil && it.R != nil && it.L.Size == it.R.Size {
			sb.WriteString(yellow.Render("≠ different content") + dim.Render(" (same size)") + "\n")
		}
		sb.WriteString(typeLines(b, it))
	case it.L != nil && it.R != nil:
		sb.WriteString(diffSides(it, it.Path, lb, rb, width))
	default:
		side, body := "local", lb
		if it.L == nil {
			side, body = "remote", rb
		}
		sb.WriteString(dim.Render("only on "+side+":") + "\n\n" + string(body))
	}
	return sb.String(), nil
}

// diffSides: − is the side apply replaces, + the side that stays
func diffSides(it Item, rel string, local, backup []byte, width int) string {
	type side struct {
		name string
		st   lipgloss.Style
		data []byte
	}
	old, keep := side{"LOCAL", cyan, local}, side{"REMOTE", magenta, backup}
	what := ""
	switch it.Choice {
	case Local:
		old, keep, what = keep, old, "PUSH: "
	case Remote:
		what = "PULL: "
	}
	hdr := dim.Render(what) + red.Render("− ") + old.st.Render(old.name) + dim.Render(" (replaced)   ") +
		green.Render("+ ") + keep.st.Render(keep.name) + dim.Render(" (stays)")
	if what == "" {
		hdr = red.Render("− ") + old.st.Render(old.name) + "   " + green.Render("+ ") + keep.st.Render(keep.name)
	}
	return hdr + "\n" + diffText(rel, old.name, keep.name, old.data, keep.data, width)
}

func diffText(rel, oldName, newName string, old, new []byte, width int) string {
	dir, err := os.MkdirTemp("", "gzsync-prev-*")
	if err != nil {
		return err.Error()
	}
	defer os.RemoveAll(dir)
	base := filepath.Base(rel) // keep the extension for syntax detection
	of, nf := filepath.Join(dir, oldName+"."+base), filepath.Join(dir, newName+"."+base)
	if err := errors.Join(os.WriteFile(of, old, 0o644), os.WriteFile(nf, new, 0o644)); err != nil {
		return err.Error()
	}
	if _, err := exec.LookPath("difft"); err == nil {
		out, _ := exec.Command("difft", "--color=always", "--display=side-by-side-show-both",
			fmt.Sprintf("--width=%d", width), of, nf).Output()
		if len(out) > 0 {
			return dim.Render(fmt.Sprintf("%-*s%s", width/2, oldName, newName)) + "\n" + string(out)
		}
	}
	out, _ := exec.Command("diff", "-u", "--label", oldName, "--label", newName, of, nf).Output()
	var sb strings.Builder
	lines := strings.Split(string(out), "\n")
	if len(lines) > 2 {
		lines = lines[2:] // ---/+++ header
	}
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "+"):
			l = green.Render(l)
		case strings.HasPrefix(l, "-"):
			l = red.Render(l)
		case strings.HasPrefix(l, "@@"):
			l = dim.Render(l)
		}
		sb.WriteString(l + "\n")
	}
	return sb.String()
}

func imagePreview(b Backup, it Item, width, height int) string {
	if (it.L != nil && it.L.Size > maxImage) || (it.R != nil && it.R.Size > maxImage) {
		return dim.Render("(too big to preview)")
	}
	var lb, rb []byte
	var err error
	if it.L != nil {
		if lb, err = b.Src.Read(it.Path); err != nil {
			return red.Render(err.Error())
		}
	}
	if it.R != nil {
		if rb, err = b.Dst.Read(it.Path); err != nil {
			return red.Render(err.Error())
		}
	}
	if it.L != nil && it.R != nil && bytes.Equal(lb, rb) {
		return green.Render("✓ same content — only the date differs") + "\n\n" +
			imagePanel(lb, nil, true, false, width, height-2)
	}
	return imagePanel(lb, rb, it.L != nil, it.R != nil, width, height)
}

func typeLines(b Backup, it Item) string {
	var sb strings.Builder
	if it.L != nil {
		sb.WriteString(dim.Render("local:  ") + fileType(b.Src, it.Path) + "\n")
	}
	if it.R != nil {
		sb.WriteString(dim.Render("remote: ") + fileType(b.Dst, it.Path) + "\n")
	}
	return sb.String()
}

func wrapPath(p string, w int) string {
	var lines []string
	cur := ""
	for _, part := range strings.SplitAfter(p, "/") {
		if cur != "" && ansi.StringWidth(cur+part) > w {
			lines = append(lines, cur)
			cur = ""
		}
		cur += part
	}
	lines = append(lines, cur)
	return ansi.Hardwrap(strings.Join(lines, "\n"), w, true)
}
