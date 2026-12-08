package app

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	dim     = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	red     = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	green   = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	yellow  = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	blue    = lipgloss.NewStyle().Foreground(lipgloss.Color("4"))
	magenta = lipgloss.NewStyle().Foreground(lipgloss.Color("5"))
	cyan    = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	bold    = lipgloss.NewStyle().Bold(true)
	tabOn   = lipgloss.NewStyle().Reverse(true).Bold(true).Padding(0, 1)
	tabOff  = lipgloss.NewStyle().Padding(0, 1)
	panel   = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("8"))
)

const (
	onlyLocal = iota
	onlyRemote
	localNewer
	remoteNewer
	sameDate
)

func kind(it *Item) int {
	switch {
	case it.R == nil:
		return onlyLocal
	case it.L == nil:
		return onlyRemote
	}
	return [...]int{sameDate, localNewer, remoteNewer}[it.Newer()]
}

var kindGlyph = [...]string{
	onlyLocal:   green.Render("+") + dim.Render("-"),
	onlyRemote:  dim.Render("-") + green.Render("+"),
	localNewer:  yellow.Render("↑") + dim.Render("-"),
	remoteNewer: dim.Render("-") + yellow.Render("↑"),
	sameDate:    red.Render("≠≠"),
}

func sides(it *Item) string { return kindGlyph[kind(it)] }

func actionStyle(it *Item) lipgloss.Style { return actionColor(it.Action()) }

func actionColor(a string) lipgloss.Style {
	switch {
	case strings.HasPrefix(a, "del"):
		return red
	case a == "push":
		return blue
	case a == "pull":
		return magenta
	}
	return dim
}

var mounts = readMounts()

func readMounts() []string {
	data, _ := os.ReadFile("/proc/self/mounts")
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[1] == "/" {
			continue
		}
		// /proc/mounts escapes these as \ooo
		out = append(out, strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(f[1]))
	}
	return out
}

// root: the deepest of $HOME and the mount points containing p
func root(p string) string {
	best := ""
	cands := mounts
	if home, err := os.UserHomeDir(); err == nil {
		cands = append([]string{home}, mounts...)
	}
	for _, c := range cands {
		if strings.HasPrefix(p, c+"/") && len(c) > len(best) {
			best = c
		}
	}
	return best
}

func showEndpoint(e Endpoint, st lipgloss.Style) string {
	if !e.Local() {
		return st.Render(e.Host) + dim.Render(":"+e.Path)
	}
	r := root(e.Path)
	return st.Render(r) + dim.Render(e.Path[len(r):])
}

func (m *model) summary(t *tab) string {
	if t.scanning || t.res.Err != nil || len(t.res.Items) == 0 {
		return ""
	}
	var kinds [len(kindGlyph)]int
	acts := map[string]int{}
	for _, it := range t.res.Items {
		kinds[kind(it)]++
		if it.Confirmed && it.Choice != Skip {
			acts[it.Action()]++
		}
	}
	var left []string
	for k, n := range kinds {
		if n > 0 {
			left = append(left, fmt.Sprintf("%d %s", n, kindGlyph[k]))
		}
	}
	l := fmt.Sprintf("%d differ: %s", len(t.res.Items), strings.Join(left, dim.Render(" · ")))

	var right []string
	for _, a := range []string{"push", "pull", "del remote", "del local"} {
		if n := acts[a]; n > 0 {
			right = append(right, fmt.Sprintf("%d %s", n, actionColor(a).Render(a)))
		}
	}
	r := dim.Render("nothing marked")
	if len(right) > 0 {
		r = green.Render("✓ ") + strings.Join(right, dim.Render(" · "))
	}
	r += dim.Render(fmt.Sprintf("   all tabs: %d", m.totalPending()))

	gap := m.w - ansi.StringWidth(l) - ansi.StringWidth(r)
	if gap < 2 {
		return l + "  " + r
	}
	return l + strings.Repeat(" ", gap) + r
}

type tab struct {
	b        Backup
	scanning bool
	res      ScanResult
	cur, off int
	rows     []row
	rowOf    []int // item index → row
	gen      int   // bumped per rescan, part of preview cache keys
}

type row struct {
	dir  string
	item int
}

func (t *tab) buildRows() {
	t.rows, t.rowOf = t.rows[:0], make([]int, len(t.res.Items))
	prev := "\x00"
	for i, it := range t.res.Items {
		if d := path.Dir(it.Path); d != prev {
			t.rows = append(t.rows, row{dir: d, item: -1})
			prev = d
		}
		t.rowOf[i] = len(t.rows)
		t.rows = append(t.rows, row{item: i})
	}
}

func (t *tab) sel() *Item {
	if t.scanning || t.cur >= len(t.res.Items) {
		return nil
	}
	return t.res.Items[t.cur]
}

func (t *tab) pending() (n int) {
	for _, it := range t.res.Items {
		if it.Confirmed && (it.Choice == Local || it.Choice == Remote) {
			n++
		}
	}
	return
}

type mode int

const (
	mMain mode = iota
	mReview
	mApplying
	mLog
)

type model struct {
	tabs      []*tab
	ti        int
	w, h      int
	diff      viewport.Model
	page      viewport.Model // review / apply screens
	mode      mode
	status    string
	cache     map[string]string
	want      string // preview key being waited for
	edit      []string
	self      string
	quitArmed bool
	applyCh   chan string
	out       string
	outLine   string // progress line rsync rewrites with \r
}

type (
	scanMsg struct {
		ti  int
		res ScanResult
	}
	previewTick struct{ key string }
	previewMsg  struct {
		key, text string
		jobs      []job
	}
	fillMsg    struct{ key, marker, line string }
	applyChunk string
	applyDone  struct{}
	editReady  struct {
		ti               int
		left, right, dir string
		writeBack        func() error // nil when edited in place
		err              error
	}
	editDone struct {
		ti  int
		dir string
		err error
	}
)

func newModel(cfg *Config, query string) *model {
	m := &model{cache: map[string]string{}, diff: viewport.New(0, 0), page: viewport.New(0, 0),
		edit: strings.Fields(cfg.Edit), self: cfg.Self}
	for i, b := range cfg.Backups {
		m.tabs = append(m.tabs, &tab{b: b, scanning: true})
		if query != "" && m.ti == 0 && strings.Contains(strings.ToLower(b.Name), strings.ToLower(query)) {
			m.ti = i
		}
	}
	return m
}

func scanCmd(ti int, b Backup) tea.Cmd {
	return func() tea.Msg { return scanMsg{ti, scanBackup(b)} }
}

func (m *model) rescan(ti int) tea.Cmd {
	m.tabs[ti].scanning = true
	return scanCmd(ti, m.tabs[ti].b)
}

func (m *model) rescanAll() tea.Cmd {
	var cmds []tea.Cmd
	for i := range m.tabs {
		cmds = append(cmds, m.rescan(i))
	}
	return tea.Batch(cmds...)
}

func (m *model) Init() tea.Cmd { return m.rescanAll() }

func (m *model) leftW() int { return max(30, min(70, m.w*2/5)) }
func (m *model) bodyH() int { return max(5, m.h-3) }
func (m *model) listRows() int {
	return max(1, m.bodyH()-3-len(notes(m.tabs[m.ti]))) // borders + column header
}

func notes(t *tab) []string {
	var n []string
	if t.res.Warn != "" {
		n = append(n, red.Render(t.res.Warn))
	}
	if len(t.res.Skipped) > 0 {
		n = append(n, yellow.Render(fmt.Sprintf("left out, unreadable (%d): ", len(t.res.Skipped))+strings.Join(t.res.Skipped, " · ")))
	}
	return n
}

func (m *model) resize() {
	m.diff.Width = m.w - m.leftW() - 2
	m.diff.Height = m.bodyH() - 2
	m.page.Width, m.page.Height = m.w, m.h-1
	m.clamp()
}

func (m *model) clamp() {
	t := m.tabs[m.ti]
	n, rows := len(t.res.Items), m.listRows()
	t.cur = max(0, min(t.cur, n-1))
	if n == 0 || len(t.rowOf) != n {
		t.off = 0
		return
	}
	r := t.rowOf[t.cur]
	top := r // keep the folder header visible
	if r > 0 && t.rows[r-1].item < 0 {
		top = r - 1
	}
	if top < t.off {
		t.off = top
	}
	if r >= t.off+rows {
		t.off = r - rows + 1
	}
	t.off = max(0, min(t.off, len(t.rows)-rows))
}

func (m *model) setDiff(s string) {
	for mk, txt := range markerText {
		s = strings.Replace(s, mk, dim.Render(txt), 1)
	}
	lines := strings.Split(strings.ReplaceAll(s, "\t", "    "), "\n")
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, m.diff.Width, "…")
	}
	m.diff.SetContent(strings.Join(lines, "\n"))
	m.diff.GotoTop()
}

func (m *model) schedulePreview() tea.Cmd {
	t := m.tabs[m.ti]
	it := t.sel()
	if it == nil {
		m.want = ""
		switch {
		case t.scanning:
			m.setDiff(dim.Render("scanning…"))
		case t.res.Err != nil:
			m.setDiff(red.Render(t.res.Err.Error()))
		default:
			m.setDiff(green.Render("✓ in sync"))
		}
		return nil
	}
	key := fmt.Sprintf("%d|%d|%dx%d|%d|%s", m.ti, t.gen, m.diff.Width, m.diff.Height, it.Choice, it.Path)
	if key == m.want {
		return nil
	}
	m.want = key
	if s, ok := m.cache[key]; ok {
		m.setDiff(s)
		return nil
	}
	m.setDiff(dim.Render("loading…"))
	return tea.Tick(120*time.Millisecond, func(time.Time) tea.Msg { return previewTick{key} })
}

func (m *model) loadPreview(key string) tea.Cmd {
	t := m.tabs[m.ti]
	it := t.sel()
	if it == nil {
		return nil
	}
	b, item, w, h := t.b, *it, m.diff.Width, m.diff.Height
	return func() tea.Msg {
		text, jobs := buildPreview(b, item, w, h)
		return previewMsg{key, text, jobs}
	}
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if isModEnter(msg) {
		msg = tea.KeyMsg{Type: tea.KeyEnter, Alt: true}
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		m.resize()
		m.want = ""
		return m, m.schedulePreview()

	case scanMsg:
		t := m.tabs[msg.ti]
		var curPath string
		if it := t.sel(); it != nil {
			curPath = it.Path
		}
		// keep decisions for files that didn't change
		old := map[string]*Item{}
		for _, it := range t.res.Items {
			old[it.Path] = it
		}
		for i, it := range msg.res.Items {
			if o, ok := old[it.Path]; ok && msg.res.Warn == "" && same(o.L, it.L) && same(o.R, it.R) {
				it.Choice, it.Confirmed = o.Choice, o.Confirmed
			}
			if it.Path == curPath {
				t.cur = i
			}
		}
		t.res, t.scanning = msg.res, false
		t.buildRows()
		t.gen++
		if msg.ti == m.ti {
			m.clamp()
			m.want = ""
			return m, m.schedulePreview()
		}
		return m, nil

	case previewTick:
		if msg.key == m.want {
			return m, m.loadPreview(msg.key)
		}
		return m, nil

	case previewMsg:
		m.cache[msg.key] = msg.text
		if msg.key == m.want {
			m.setDiff(msg.text)
		}
		var cmds []tea.Cmd
		for _, j := range msg.jobs {
			key := msg.key
			cmds = append(cmds, func() tea.Msg { return fillMsg{key, j.marker, j.run()} })
		}
		return m, tea.Batch(cmds...)

	case fillMsg:
		text := strings.Replace(m.cache[msg.key], msg.marker, msg.line, 1)
		m.cache[msg.key] = text
		if msg.key == m.want {
			y := m.diff.YOffset
			m.setDiff(text)
			m.diff.SetYOffset(y)
		}
		return m, nil

	case applyChunk:
		m.addOutput(string(msg))
		return m, m.waitApply()

	case applyDone:
		m.mode = mLog
		m.addOutput("\n" + dim.Render("esc/q/⏎ back"))
		return m, m.rescanAll()

	case editReady:
		if msg.err != nil {
			m.status = red.Render("edit: " + msg.err.Error())
			return m, nil
		}
		args := append(append([]string{}, m.edit[1:]...), msg.left, msg.right)
		if filepath.Base(m.edit[0]) == "nvim" {
			args = append(args, "-c", "1wincmd w | setlocal winbar=LOCAL | 2wincmd w | setlocal winbar=REMOTE | 1wincmd w")
		}
		c := exec.Command(m.edit[0], args...)
		return m, tea.ExecProcess(c, func(err error) tea.Msg {
			if err == nil && msg.writeBack != nil {
				err = msg.writeBack()
			}
			return editDone{msg.ti, msg.dir, err}
		})

	case editDone:
		os.RemoveAll(msg.dir)
		m.status = "rescanning…  if you saved local it's now the newer one; check its pick and mark it"
		if msg.err != nil {
			m.status = red.Render("edit: " + msg.err.Error())
		}
		return m, m.rescan(msg.ti)

	case tea.MouseMsg:
		return m, m.mouse(msg)

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		switch m.mode {
		case mReview:
			return m, m.keyReview(msg.String())
		case mLog:
			switch msg.String() {
			case "esc", "q", "enter":
				m.mode = mMain
				return m, tea.EnableMouseCellMotion
			default:
				m.pageKey(msg.String())
			}
			return m, nil
		case mApplying:
			m.pageKey(msg.String())
			return m, nil
		}
		return m, m.keyMain(msg.String())
	}
	return m, nil
}

// Bubble Tea v1 has no shift/ctrl+enter: match the raw CSI-u / modifyOtherKeys bytes
func isModEnter(msg tea.Msg) bool {
	if k, ok := msg.(tea.KeyMsg); ok {
		return k.String() == "alt+enter" || k.String() == "ctrl+j"
	}
	v := reflect.ValueOf(msg)
	if v.Kind() != reflect.Slice || v.Type().Elem().Kind() != reflect.Uint8 || v.Type().Name() != "unknownCSISequenceMsg" {
		return false
	}
	switch string(v.Bytes()) {
	case "\x1b[13;2u", "\x1b[13;5u", "\x1b[13;6u", "\x1b[27;2;13~", "\x1b[27;5;13~", "\x1b[27;6;13~":
		return true
	}
	return false
}

func (m *model) pageKey(k string) {
	switch k {
	case "j", "down":
		m.page.ScrollDown(1)
	case "k", "up":
		m.page.ScrollUp(1)
	case "ctrl+d", "pgdown", " ":
		m.page.HalfPageDown()
	case "ctrl+u", "pgup":
		m.page.HalfPageUp()
	case "g", "home":
		m.page.GotoTop()
	case "G", "end":
		m.page.GotoBottom()
	}
}

func (m *model) mouse(msg tea.MouseMsg) tea.Cmd {
	if m.mode != mMain {
		switch msg.Button {
		case tea.MouseButtonWheelDown:
			m.page.ScrollDown(3)
		case tea.MouseButtonWheelUp:
			m.page.ScrollUp(3)
		}
		return nil
	}
	inList := msg.X < m.leftW()
	switch {
	case msg.Button == tea.MouseButtonWheelDown && !inList:
		m.diff.ScrollDown(3)
	case msg.Button == tea.MouseButtonWheelUp && !inList:
		m.diff.ScrollUp(3)
	case msg.Button == tea.MouseButtonWheelDown:
		return m.move(3)
	case msg.Button == tea.MouseButtonWheelUp:
		return m.move(-3)
	case msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress && inList:
		t := m.tabs[m.ti]
		first := 4 + len(notes(t)) // tabs, paths, border, column header
		if row := msg.Y - first; row >= 0 && row < m.listRows() {
			if i := t.off + row; i < len(t.rows) && t.rows[i].item >= 0 {
				return m.move(t.rows[i].item - t.cur)
			}
		}
	}
	return nil
}

func (m *model) move(d int) tea.Cmd {
	m.tabs[m.ti].cur += d
	m.clamp()
	return m.schedulePreview()
}

func (m *model) switchTab(i int) tea.Cmd {
	m.ti = (i + len(m.tabs)) % len(m.tabs)
	m.clamp()
	return m.schedulePreview()
}

func (m *model) totalPending() (n int) {
	for _, t := range m.tabs {
		n += t.pending()
	}
	return
}

func (m *model) keyMain(k string) tea.Cmd {
	m.status = ""
	if k != "q" {
		m.quitArmed = false
	}
	t := m.tabs[m.ti]
	it := t.sel()
	page := max(1, m.listRows()/2)

	switch k {
	case "q":
		if n := m.totalPending(); n > 0 && !m.quitArmed {
			m.quitArmed = true
			m.status = yellow.Render(fmt.Sprintf("%d marked changes not applied — q again to quit", n))
			return nil
		}
		return tea.Quit
	case "tab", "]":
		return m.switchTab(m.ti + 1)
	case "shift+tab", "[":
		return m.switchTab(m.ti - 1)
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		if i := int(k[0] - '1'); i < len(m.tabs) {
			return m.switchTab(i)
		}
	case "j", "down":
		return m.move(1)
	case "k", "up":
		return m.move(-1)
	case "ctrl+d", "pgdown":
		return m.move(page)
	case "ctrl+u", "pgup":
		return m.move(-page)
	case "g", "home":
		return m.move(-len(t.res.Items))
	case "G", "end":
		return m.move(len(t.res.Items))
	case "J", "shift+down":
		m.diff.ScrollDown(3)
	case "K", "shift+up":
		m.diff.ScrollUp(3)
	case "}":
		m.diff.HalfPageDown()
	case "{":
		m.diff.HalfPageUp()
	case "r":
		m.want = ""
		return m.rescan(m.ti)
	case "R":
		m.want = ""
		return m.rescanAll()
	case "alt+enter":
		return m.openReview()
	}
	if t.scanning || it == nil {
		return nil
	}

	switch k {
	case "h", "left":
		it.Choice, it.Confirmed = Local, true
		return m.move(1)
	case "l", "right":
		it.Choice, it.Confirmed = Remote, true
		return m.move(1)
	case "s":
		it.Choice, it.Confirmed = Skip, true
		return m.move(1)
	case "enter", " ":
		if it.Choice == None {
			m.status = yellow.Render("no pick for this file — choose with h (local) or l (remote)")
			return nil
		}
		it.Confirmed = !it.Confirmed
		if it.Confirmed {
			return m.move(1)
		}
	case "A":
		if t.res.Warn != "" {
			m.status = red.Render("refusing bulk action: " + t.res.Warn)
			return nil
		}
		n, left := 0, 0
		for _, x := range t.res.Items {
			switch {
			case x.Confirmed:
			case x.Choice == None:
				left++
			default:
				x.Confirmed = true
				n++
			}
		}
		m.status = fmt.Sprintf("marked %d · %d without a pick left for you", n, left)
	case "H", "L", "shift+left", "shift+right":
		if t.res.Warn != "" {
			m.status = red.Render("refusing bulk action: " + t.res.Warn)
			return nil
		}
		side, word := Local, cyan.Render("LOCAL")
		if k == "L" || k == "shift+right" {
			side, word = Remote, magenta.Render("REMOTE")
		}
		for _, x := range t.res.Items {
			x.Choice, x.Confirmed = side, true
		}
		m.status = fmt.Sprintf("all %d files → keep %s", len(t.res.Items), word)
	case "e":
		m.status = "opening…  (LEFT = local: whatever you save there is kept; RIGHT = remote, read-only copy)"
		return editCmd(m.ti, t.b, *it)
	}
	return nil
}

// local is edited in place (or an empty temp, saved if written); backup is a throwaway copy
func editCmd(ti int, b Backup, it Item) tea.Cmd {
	return func() tea.Msg {
		fail := func(err error) tea.Msg { return editReady{ti: ti, err: err} }
		dir, err := os.MkdirTemp("", "gzsync-edit-*")
		if err != nil {
			return fail(err)
		}
		temp := func(label string, data []byte) (string, error) {
			f := filepath.Join(dir, label+"."+filepath.Base(it.Path))
			return f, os.WriteFile(f, data, 0o644)
		}
		var rdata, ldata []byte
		if it.R != nil {
			rdata, err = b.Dst.Read(it.Path)
		}
		right := ""
		if err == nil {
			right, err = temp("REMOTE", rdata)
		}
		left := b.Src.Path + it.Path
		if err == nil {
			if it.L != nil {
				ldata, err = os.ReadFile(left)
			} else {
				left, err = temp("LOCAL", nil)
			}
		}
		if err == nil && (isBinary(ldata) || isBinary(rdata)) {
			err = fmt.Errorf("text files only")
		}
		if err != nil {
			os.RemoveAll(dir)
			return fail(err)
		}
		msg := editReady{ti: ti, left: left, right: right, dir: dir}
		if it.L == nil {
			msg.writeBack = func() error {
				data, err := os.ReadFile(left)
				if err != nil || len(data) == 0 {
					return err
				}
				return b.Src.Write(it.Path, data)
			}
		}
		return msg
	}
}

func (m *model) openReview() tea.Cmd {
	if m.totalPending() == 0 {
		m.status = yellow.Render("nothing marked yet")
		return nil
	}
	var sb strings.Builder
	sb.WriteString(bold.Render("Apply marked changes") + "\n\n")
	unconf, skipped := 0, 0
	for _, t := range m.tabs {
		counts := map[string]int{}
		var rows []string
		for _, it := range t.res.Items {
			switch {
			case !it.Confirmed:
				unconf++
			case it.Choice == Skip:
				skipped++
			default:
				counts[it.Action()]++
				rows = append(rows, "  "+actionStyle(it).Render(fmt.Sprintf("%-10s", it.Action()))+" "+it.Path)
			}
		}
		if len(rows) == 0 {
			continue
		}
		var parts []string
		for _, a := range []string{"push", "pull", "del remote", "del local"} {
			if counts[a] > 0 {
				parts = append(parts, fmt.Sprintf("%s %d", a, counts[a]))
			}
		}
		fmt.Fprintf(&sb, "%s  %s\n%s\n\n", bold.Render(t.b.Name), dim.Render(strings.Join(parts, " · ")), strings.Join(rows, "\n"))
	}
	fmt.Fprintf(&sb, "%s\n", dim.Render(fmt.Sprintf("not applied: %d unmarked, %d skipped", unconf, skipped)))
	sb.WriteString(yellow.Render("overwrites and deletes are final (no trash)") + "\n\n")
	sb.WriteString(bold.Render("y") + " apply   " + bold.Render("esc") + " back")
	m.page.SetContent(sb.String())
	m.page.GotoTop()
	m.mode = mReview
	return tea.DisableMouse // so text can be selected
}

type chanWriter chan string

func (c chanWriter) Write(p []byte) (int, error) {
	c <- string(p)
	return len(p), nil
}

func (m *model) waitApply() tea.Cmd {
	ch := m.applyCh
	return func() tea.Msg {
		if s, ok := <-ch; ok {
			return applyChunk(s)
		}
		return applyDone{}
	}
}

// rsync rewrites its progress line with \r
func (m *model) addOutput(s string) {
	for _, r := range s {
		switch r {
		case '\n':
			m.out += m.outLine + "\n"
			m.outLine = ""
		case '\r':
			m.outLine = ""
		default:
			m.outLine += string(r)
		}
	}
	atBottom := m.page.AtBottom()
	m.page.SetContent(m.out + yellow.Render(m.outLine))
	if atBottom || m.mode == mApplying {
		m.page.GotoBottom()
	}
}

func (m *model) keyReview(k string) tea.Cmd {
	switch k {
	case "esc", "q":
		m.mode = mMain
		return tea.EnableMouseCellMotion
	case "y":
		m.mode = mApplying
		m.out, m.outLine = "", ""
		m.page.SetContent(bold.Render("applying…"))
		type job struct {
			b     Backup
			items []*Item
		}
		var jobs []job
		for _, t := range m.tabs {
			if t.pending() > 0 {
				jobs = append(jobs, job{t.b, t.res.Items})
			}
		}
		ch := make(chan string, 64)
		m.applyCh = ch
		go func() {
			w := chanWriter(ch)
			for _, j := range jobs {
				fmt.Fprintf(w, "%s\n", bold.Render(j.b.Name))
				if err := applyBackup(j.b, j.items, w); err != nil {
					fmt.Fprintf(w, "%s\n\n", red.Render("ERROR: "+err.Error()))
				} else {
					fmt.Fprintf(w, "%s\n\n", green.Render("ok"))
				}
			}
			close(ch)
		}()
		return m.waitApply()
	default:
		m.pageKey(k)
	}
	return nil
}

// "_OSTs/…/2005 - Animal Crossing Wild World/"
func shortDir(d string, w int) string {
	if ansi.StringWidth(d) <= w {
		return d
	}
	parts := strings.Split(strings.TrimSuffix(d, "/"), "/")
	for keep := len(parts) - 2; keep >= 1; keep-- {
		s := parts[0] + "/…/" + strings.Join(parts[len(parts)-keep:], "/") + "/"
		if ansi.StringWidth(s) <= w {
			return s
		}
	}
	return truncLeft(d, w)
}

func shortName(n string, w int) string {
	if ansi.StringWidth(n) <= w || w < 5 {
		return n
	}
	r := []rune(n)
	tail := []rune{}
	for i := len(r) - 1; i >= 0 && ansi.StringWidth(string(tail)) < (w-1)/3; i-- {
		tail = append([]rune{r[i]}, tail...)
	}
	head := ansi.Truncate(n, w-1-ansi.StringWidth(string(tail)), "")
	return head + "…" + string(tail)
}

func truncLeft(s string, w int) string {
	if ansi.StringWidth(s) <= w {
		return s
	}
	r := []rune(s)
	for len(r) > 0 && ansi.StringWidth(string(r))+1 > w {
		r = r[1:]
	}
	return "…" + string(r)
}

func (m *model) tabBar() string {
	var parts []string
	for i, t := range m.tabs {
		badge := fmt.Sprint(len(t.res.Items))
		switch {
		case t.scanning:
			badge = "…"
		case t.res.Err != nil:
			badge = "✗"
		case t.res.Warn != "":
			badge = "⚠"
		case len(t.res.Items) == 0:
			badge = "✓"
		case t.pending() > 0:
			badge = fmt.Sprintf("%d/%d", t.pending(), len(t.res.Items))
		}
		if len(t.res.Skipped) > 0 && !t.scanning {
			badge += "⚠"
		}
		label := fmt.Sprintf("%d %s %s", i+1, t.b.Name, badge)
		if i == m.ti {
			parts = append(parts, tabOn.Render(label))
		} else {
			parts = append(parts, tabOff.Render(label))
		}
	}
	return ansi.Truncate(strings.Join(parts, dim.Render("│"))+dim.Render("   on "+m.self), m.w, "…")
}

func (m *model) listView(w, h int) string {
	t := m.tabs[m.ti]
	var lines []string
	switch {
	case t.scanning && len(t.res.Items) == 0:
		lines = append(lines, dim.Render("scanning…"))
	case t.res.Err != nil:
		for _, l := range strings.Split(t.res.Err.Error(), "\n") {
			for _, wl := range strings.Split(ansi.Wrap(l, w, " /"), "\n") {
				lines = append(lines, red.Render(wl))
			}
		}
	case len(t.res.Items) == 0:
		lines = append(notes(t), green.Render("✓ everything in sync"))
	default:
		lines = append(lines, notes(t)...)
		lines = append(lines, dim.Render("  ✓ action     ")+cyan.Render("L")+magenta.Render("R")+dim.Render("  file   (+ only there  ↑ newer)"))
		end := min(len(t.rows), t.off+m.listRows())
		for _, r := range t.rows[t.off:end] {
			if r.item < 0 {
				d := r.dir + "/"
				if r.dir == "." {
					d = "./"
				}
				lines = append(lines, blue.Render(shortDir(d, w)))
				continue
			}
			i, it := r.item, t.res.Items[r.item]
			cur, mark := "  ", dim.Render("·")
			if i == t.cur {
				cur = bold.Render("▶ ")
			}
			if it.Confirmed {
				mark = green.Render("✓")
			}
			p := shortName(path.Base(it.Path), w-21)
			if i == t.cur {
				p = bold.Render(p)
			}
			lines = append(lines, cur+mark+" "+actionStyle(it).Render(fmt.Sprintf("%-10s", it.Action()))+" "+
				sides(it)+"    "+p)
		}
	}
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], w, "…")
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	return strings.Join(lines, "\n")
}

func (m *model) View() string {
	if m.w == 0 {
		return ""
	}
	if m.mode != mMain {
		return m.page.View() + "\n" + dim.Render("j/k scroll")
	}
	t := m.tabs[m.ti]
	info := dim.Render("LOCAL ") + showEndpoint(t.b.Src, cyan) + dim.Render("  ⇄  REMOTE ") + showEndpoint(t.b.Dst, magenta)
	if !t.scanning && t.res.Err == nil {
		info += dim.Render(fmt.Sprintf("   %d · %d files", t.res.NL, t.res.NR))
	}
	lw, bh := m.leftW(), m.bodyH()
	left := panel.Width(lw - 2).Height(bh - 2).Render(m.listView(lw-2, bh-2))
	right := panel.Width(m.w - lw - 2).Height(bh - 2).Render(m.diff.View())
	footer := m.status
	if footer == "" {
		footer = m.summary(t)
	}
	return lipgloss.JoinVertical(lipgloss.Left,
		m.tabBar(),
		ansi.Truncate(info, m.w, "…"),
		lipgloss.JoinHorizontal(lipgloss.Top, left, right),
		ansi.Truncate(footer, m.w, "…"))
}
