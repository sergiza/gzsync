package app

// tools run on the machine that has the file; only their output travels

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"os/exec"
	"path"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/dhowden/tag"
)

func pad(s string, w int) string {
	s = ansi.Truncate(s, w, "…")
	return s + strings.Repeat(" ", max(0, w-ansi.StringWidth(s)))
}

func (e Endpoint) Exec(args ...string) ([]byte, error) {
	if e.Local() {
		out, err := exec.Command(args[0], args[1:]...).Output()
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("%s: %s", args[0], lastLine(string(ee.Stderr), err.Error()))
		}
		return out, err
	}
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = shq(a)
	}
	return sshRun(e.SSH, strings.Join(q, " "), nil)
}

func mediaKind(rel string) string {
	switch strings.ToLower(path.Ext(rel)) {
	case ".mp3", ".flac", ".m4a", ".aac", ".ogg", ".opus", ".wav", ".wma", ".aiff", ".alac":
		return "audio"
	case ".mp4", ".mkv", ".webm", ".mov", ".avi", ".m4v", ".wmv", ".mpg", ".mpeg", ".ts":
		return "video"
	case ".pdf":
		return "pdf"
	}
	return ""
}

// job fills in its marker line after the rest of the preview is shown
type job struct {
	marker string
	run    func() string
}

const (
	hashMarker = "\x00hash\x00"
	techMarker = "\x00tech\x00"
)

var markerText = map[string]string{
	hashMarker: "checking content…",
	techMarker: "reading duration/bitrate…",
}

func md5Of(e Endpoint, rel string) (string, error) {
	out, err := e.Exec("md5sum", "--", e.Path+rel)
	if err != nil {
		return "", err
	}
	sum, _, _ := strings.Cut(string(out), " ")
	return strings.TrimPrefix(sum, `\`), nil // md5sum prefixes "\" for odd names
}

func contentLine(b Backup, rel string) string {
	type res struct {
		sum string
		err error
	}
	lc, rc := make(chan res), make(chan res)
	go func() { s, err := md5Of(b.Src, rel); lc <- res{s, err} }()
	go func() { s, err := md5Of(b.Dst, rel); rc <- res{s, err} }()
	l, r := <-lc, <-rc
	switch {
	case l.err != nil || r.err != nil:
		return red.Render("content check failed: " + errorsJoin(l.err, r.err))
	case l.sum == r.sum:
		return green.Render("✓ same content") + dim.Render(" (md5 "+l.sum[:8]+"…) — only the date differs")
	}
	return yellow.Render("≠ different content") + dim.Render(" (same size)")
}

func errorsJoin(errs ...error) string {
	var s []string
	for _, e := range errs {
		if e != nil {
			s = append(s, e.Error())
		}
	}
	return strings.Join(s, "; ")
}

type probe struct {
	Format struct {
		Duration string            `json:"duration"`
		BitRate  string            `json:"bit_rate"`
		Tags     map[string]string `json:"tags"`
	} `json:"format"`
	Streams []struct {
		CodecType   string            `json:"codec_type"`
		CodecName   string            `json:"codec_name"`
		Width       int               `json:"width"`
		Height      int               `json:"height"`
		SampleRate  string            `json:"sample_rate"`
		Channels    int               `json:"channels"`
		BitRate     string            `json:"bit_rate"`
		FrameRate   string            `json:"avg_frame_rate"`
		Tags        map[string]string `json:"tags"`
		Disposition struct {
			AttachedPic int `json:"attached_pic"`
		} `json:"disposition"`
	} `json:"streams"`
}

func probeFile(e Endpoint, rel string) (*probe, error) {
	out, err := e.Exec("ffprobe", "-v", "error", "-print_format", "json", "-show_format", "-show_streams", e.Path+rel)
	if err != nil {
		return nil, err
	}
	var p probe
	return &p, json.Unmarshal(out, &p)
}

func (p *probe) tag(names ...string) string {
	maps := []map[string]string{p.Format.Tags}
	for _, s := range p.Streams {
		maps = append(maps, s.Tags)
	}
	for _, m := range maps {
		for k, v := range m {
			for _, n := range names {
				if strings.EqualFold(k, n) {
					return clean(v)
				}
			}
		}
	}
	return ""
}

func clock(secs string) string {
	f, err := strconv.ParseFloat(secs, 64)
	if err != nil || f <= 0 {
		return ""
	}
	s := int(f + 0.5)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func kbps(bits string) string {
	n, err := strconv.Atoi(bits)
	if err != nil || n <= 0 {
		return ""
	}
	return fmt.Sprintf("%dk", (n+500)/1000)
}

func (p *probe) rows(kind string, tags bool) [][2]string {
	var rows [][2]string
	add := func(k, v string) { rows = append(rows, [2]string{k, v}) }
	if kind == "audio" && tags {
		add("title", p.tag("title"))
		add("artist", p.tag("artist"))
		add("album", p.tag("album"))
		add("album artist", p.tag("album_artist", "albumartist", "album artist"))
		add("date", p.tag("date", "year"))
		add("track", p.tag("track"))
		add("disc", p.tag("disc"))
		add("genre", p.tag("genre"))
	}
	add("duration", clock(p.Format.Duration))
	add("bitrate", kbps(p.Format.BitRate))
	cover := "—"
	for _, s := range p.Streams {
		switch {
		case s.CodecType == "video" && s.Disposition.AttachedPic == 1:
			cover = fmt.Sprintf("%d×%d %s", s.Width, s.Height, s.CodecName)
		case s.CodecType == "video":
			fps := ""
			if n, d, ok := strings.Cut(s.FrameRate, "/"); ok {
				nf, _ := strconv.ParseFloat(n, 64)
				df, _ := strconv.ParseFloat(d, 64)
				if df > 0 {
					fps = fmt.Sprintf(" %.3gfps", nf/df)
				}
			}
			add("video", fmt.Sprintf("%d×%d %s%s", s.Width, s.Height, s.CodecName, fps))
		case s.CodecType == "audio":
			ch := map[int]string{1: "mono", 2: "stereo"}[s.Channels]
			if ch == "" {
				ch = fmt.Sprintf("%dch", s.Channels)
			}
			add("audio", strings.TrimSpace(fmt.Sprintf("%s %sHz %s %s", s.CodecName, s.SampleRate, ch, kbps(s.BitRate))))
		}
	}
	if kind == "audio" && tags {
		add("cover", cover)
	}
	return rows
}

func still(e Endpoint, rel, kind string, p *probe) []byte {
	args := []string{"ffmpeg", "-v", "error"}
	if kind == "video" {
		if f, err := strconv.ParseFloat(p.Format.Duration, 64); err == nil && f > 0 {
			args = append(args, "-ss", fmt.Sprintf("%.1f", f/10))
		}
	}
	args = append(args, "-i", e.Path+rel, "-an", "-map", "0:v:0", "-frames:v", "1",
		"-vf", `scale=min(640\,iw):-2`, "-c:v", "mjpeg", "-q:v", "4", "-f", "image2pipe", "-")
	out, err := e.Exec(args...)
	if err != nil || len(out) == 0 {
		return nil
	}
	return out
}

func sideTable(rows [2][][2]string, has [2]bool, width int, header bool) string {
	n := len(rows[0])
	if len(rows[1]) > n {
		n = len(rows[1])
	}
	labelW := 13
	colW := max(10, (width-labelW-2)/2)
	get := func(side, i int) (string, string) {
		if !has[side] || i >= len(rows[side]) {
			return "", ""
		}
		return rows[side][i][0], rows[side][i][1]
	}
	var sb strings.Builder
	hdr := pad("", labelW)
	if has[0] {
		hdr += cyan.Render(pad("LOCAL", colW))
	} else {
		hdr += pad("", colW)
	}
	if has[1] {
		hdr += magenta.Render("REMOTE")
	}
	if header {
		sb.WriteString(hdr + "\n")
	}
	for i := range n {
		k0, v0 := get(0, i)
		k1, v1 := get(1, i)
		label := k0
		if label == "" {
			label = k1
		}
		if v0 == "" && v1 == "" {
			continue
		}
		mark := ""
		if has[0] && has[1] && v0 != v1 {
			mark = yellow.Render(" ←")
		}
		line := dim.Render(pad(label, labelW)) + pad(v0, colW-1) + " " + ansi.Truncate(v1, colW-1, "…") + mark
		sb.WriteString(line + "\n")
	}
	return sb.String()
}

func mediaPreview(b Backup, it Item, kind string, width, height int) (string, []job) {
	eps := [2]Endpoint{b.Src, b.Dst}
	has := [2]bool{it.L != nil, it.R != nil}
	var (
		rows   [2][][2]string
		stills [2][]byte
		errs   [2]string
		fast   [2]bool // tags read in Go; ffprobe only for duration etc.
	)
	done := make(chan int)
	for i := range 2 {
		go func() {
			defer func() { done <- i }()
			if !has[i] {
				return
			}
			if kind == "audio" {
				if r, cover, err := readTags(eps[i], it.Path); err == nil {
					rows[i], stills[i], fast[i] = r, cover, true
					return
				}
			}
			p, err := probeFile(eps[i], it.Path)
			if err != nil {
				errs[i] = err.Error()
				return
			}
			rows[i] = p.rows(kind, true)
			if imagesOn {
				stills[i] = still(eps[i], it.Path, kind, p)
			}
		}()
	}
	<-done
	<-done

	var sb strings.Builder
	for _, e := range errs {
		if e != "" {
			sb.WriteString(red.Render(e) + "\n")
		}
	}
	sb.WriteString(sideTable(rows, has, width, true))
	var jobs []job
	if fast[0] || fast[1] {
		sb.WriteString(techMarker + "\n")
		jobs = append(jobs, job{techMarker, func() string {
			var tech [2][][2]string
			done := make(chan int)
			for i := range 2 {
				go func() {
					defer func() { done <- i }()
					if fast[i] {
						if p, err := probeFile(eps[i], it.Path); err == nil {
							tech[i] = p.rows(kind, false)
						}
					}
				}()
			}
			<-done
			<-done
			return strings.TrimSuffix(sideTable(tech, has, width, false), "\n")
		}})
	}
	sb.WriteString("\n")
	if imagesOn && (stills[0] != nil || stills[1] != nil) {
		h := height - strings.Count(sb.String(), "\n")
		sb.WriteString(imagePanel(stills[0], stills[1], stills[0] != nil, stills[1] != nil, width, h))
	}
	return sb.String(), jobs
}

// no ffmpeg here: on a slow disk just starting it can take seconds
func readTags(e Endpoint, rel string) ([][2]string, []byte, error) {
	data, err := e.ReadHead(rel, 8<<20)
	if err != nil {
		return nil, nil, err
	}
	m, err := tag.ReadFrom(bytes.NewReader(data))
	if err != nil {
		return nil, nil, err
	}
	num := func(n, total int) string {
		switch {
		case n == 0:
			return ""
		case total == 0:
			return strconv.Itoa(n)
		}
		return fmt.Sprintf("%d/%d", n, total)
	}
	year := ""
	if m.Year() > 0 {
		year = strconv.Itoa(m.Year())
	}
	cover, coverInfo := []byte(nil), "—"
	if p := m.Picture(); p != nil && len(p.Data) > 0 {
		cover = p.Data
		if cfg, format, err := image.DecodeConfig(bytes.NewReader(p.Data)); err == nil {
			coverInfo = fmt.Sprintf("%d×%d %s", cfg.Width, cfg.Height, format)
		} else {
			coverInfo = p.MIMEType
		}
	}
	return [][2]string{
		{"title", clean(m.Title())},
		{"artist", clean(m.Artist())},
		{"album", clean(m.Album())},
		{"album artist", clean(m.AlbumArtist())},
		{"date", year},
		{"track", num(m.Track())},
		{"disc", num(m.Disc())},
		{"genre", clean(m.Genre())},
		{"cover", coverInfo},
	}, cover, nil
}

// ID3v2.4 separates values with NUL (which the markers use too)
func clean(v string) string {
	parts := strings.FieldsFunc(v, func(r rune) bool { return r == 0 })
	return strings.TrimSpace(strings.Join(parts, " / "))
}

func pdfPages(e Endpoint, rel string) string {
	out, err := e.Exec("pdfinfo", e.Path+rel)
	if err != nil {
		return "?"
	}
	for _, l := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(l, "Pages:"); ok {
			return strings.TrimSpace(v)
		}
	}
	return "?"
}

func pdfPreview(b Backup, it Item, width, height int) (string, []job) {
	eps := [2]Endpoint{b.Src, b.Dst}
	has := [2]bool{it.L != nil, it.R != nil}
	var rows [2][][2]string
	var pages, texts [2][]byte
	done := make(chan int)
	for i := range 2 {
		go func() {
			defer func() { done <- i }()
			if !has[i] {
				return
			}
			rows[i] = [][2]string{{"pages", pdfPages(eps[i], it.Path)}}
			pages[i], _ = eps[i].Exec("pdftoppm", "-f", "1", "-l", "1", "-singlefile", "-png", "-scale-to", "800", eps[i].Path+it.Path)
			if has[0] && has[1] {
				texts[i], _ = eps[i].Exec("pdftotext", "-layout", eps[i].Path+it.Path, "-")
			}
		}()
	}
	<-done
	<-done
	var sb strings.Builder
	sb.WriteString(sideTable(rows, has, width, true) + "\n")
	if imagesOn && (len(pages[0]) > 0 || len(pages[1]) > 0) {
		h := min(height-strings.Count(sb.String(), "\n"), max(8, height*2/3))
		sb.WriteString(imagePanel(pages[0], pages[1], len(pages[0]) > 0, len(pages[1]) > 0, width, h) + "\n")
	}
	if has[0] && has[1] {
		switch {
		case len(texts[0]) == 0 && len(texts[1]) == 0:
		case string(texts[0]) == string(texts[1]):
			sb.WriteString(dim.Render("text is identical") + "\n")
		default:
			sb.WriteString(dim.Render("text diff:") + "\n" + diffSides(it, "page.txt", texts[0], texts[1], width))
		}
	}
	return sb.String(), nil
}

func fileType(e Endpoint, rel string) string {
	out, err := e.Exec("file", "-b", "--", e.Path+rel)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
