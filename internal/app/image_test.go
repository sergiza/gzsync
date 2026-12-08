package app

import (
	"bytes"
	"image"
	"image/jpeg"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestFitCells(t *testing.T) {
	for _, c := range []struct{ w, h, mc, mr, c, r int }{
		{400, 300, 39, 19, 39, 15}, // wide: limited by width
		{300, 900, 39, 19, 13, 19}, // tall: limited by height
		{10, 10, 0, 5, 0, 0},       // no room
	} {
		if gc, gr := fitCells(c.w, c.h, c.mc, c.mr); gc != c.c || gr != c.r {
			t.Errorf("fitCells(%d,%d,%d,%d) = %d,%d want %d,%d", c.w, c.h, c.mc, c.mr, gc, gr, c.c, c.r)
		}
	}
}

func TestImagePanel(t *testing.T) {
	var jb bytes.Buffer
	jpeg.Encode(&jb, image.NewRGBA(image.Rect(0, 0, 400, 300)), nil)
	f, _ := os.CreateTemp(t.TempDir(), "out")
	old := os.Stdout
	os.Stdout = f
	out := imagePanel(jb.Bytes(), jb.Bytes(), true, true, 80, 20)
	os.Stdout = old
	f.Close()
	sent, _ := os.ReadFile(f.Name())
	if !bytes.HasPrefix(sent, []byte("\x1b_Ga=T,U=1,f=100")) || bytes.Count(sent, []byte("a=T")) != 2 {
		t.Fatalf("transmission wrong: %q", sent[:min(len(sent), 40)])
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 16 {
		t.Fatalf("rows: %d", len(lines))
	}
	for _, l := range lines[1:] {
		if w := ansi.StringWidth(l); w != 80 {
			t.Fatalf("row width %d", w)
		}
	}
	freeImages()
}

func TestCleanTag(t *testing.T) {
	if got := clean("Kazumi Totaka\x00Asuka Ohta\x00"); got != "Kazumi Totaka / Asuka Ohta" {
		t.Fatal(got)
	}
}

func TestWrapPath(t *testing.T) {
	got := wrapPath("_CLASICA/Franz Schubert/Complete Works for Violin & Piano/02/01 Sonata.flac", 40)
	want := "_CLASICA/Franz Schubert/\nComplete Works for Violin & Piano/02/\n01 Sonata.flac"
	if got != want {
		t.Fatalf("%q", got)
	}
}

func TestShortDir(t *testing.T) {
	if got := shortDir("_OSTs/Gamer/_NINTENDO/Animal Crossing/2005 - Animal Crossing Wild World/", 45); got != "_OSTs/…/2005 - Animal Crossing Wild World/" {
		t.Fatal(got)
	}
}
