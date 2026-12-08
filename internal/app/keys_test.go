package app

import (
	"io"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

type recorder struct{ msgs *[]tea.Msg }

func (r *recorder) Init() tea.Cmd { return nil }
func (r *recorder) Update(m tea.Msg) (tea.Model, tea.Cmd) {
	*r.msgs = append(*r.msgs, m)
	return r, nil
}
func (r *recorder) View() string { return "" }

func parseKeys(t *testing.T, raw string) []tea.Msg {
	t.Helper()
	var got []tea.Msg
	p := tea.NewProgram(&recorder{&got}, tea.WithInput(strings.NewReader(raw)), tea.WithOutput(io.Discard), tea.WithoutRenderer())
	go func() { time.Sleep(150 * time.Millisecond); p.Quit() }()
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestApplyKeys(t *testing.T) {
	for name, raw := range map[string]string{
		"alt+enter (also kitty shift+enter → \\e\\r)": "\x1b\r",
		"shift+enter CSI-u":                           "\x1b[13;2u",
		"ctrl+enter CSI-u":                            "\x1b[13;5u",
		"shift+enter modifyOtherKeys":                 "\x1b[27;2;13~",
		"ctrl+enter modifyOtherKeys":                  "\x1b[27;5;13~",
		"ctrl+enter as LF":                            "\n",
	} {
		ok := false
		for _, msg := range parseKeys(t, raw) {
			ok = ok || isModEnter(msg)
		}
		if !ok {
			t.Errorf("%s: not recognised", name)
		}
	}
	for _, msg := range parseKeys(t, "\r") {
		if isModEnter(msg) {
			t.Error("plain enter must not apply")
		}
	}
}

func TestAddOutput(t *testing.T) {
	m := newModel(&Config{Edit: "nvim -d", Backups: []Backup{{Name: "x"}}}, "")
	m.addOutput("a.flac\n  1,0M  10%\r  5,0M  50%")
	m.addOutput("\r  10M 100%\nok\n")
	if m.out != "a.flac\n  10M 100%\nok\n" || m.outLine != "" {
		t.Fatalf("%q / %q", m.out, m.outLine)
	}
}
