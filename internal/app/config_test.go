package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func TestExpand(t *testing.T) {
	t.Setenv("BS_A", "/data")
	t.Setenv("BS_EMPTY", "")
	for in, want := range map[string]string{
		"$BS_A/x":             "/data/x",
		"${BS_A}/x":           "/data/x",
		"${BS_NOPE:-/def}/x":  "/def/x",
		"${BS_EMPTY:-/def}/x": "/def/x",
		"plain":               "plain",
	} {
		if got, err := expand(in); err != nil || got != want {
			t.Errorf("expand(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := expand("$BS_NOPE/chess/"); err == nil || !strings.Contains(err.Error(), "BS_NOPE") {
		t.Errorf("unset var must be an error, got %v", err)
	}
}

func TestParseBackup(t *testing.T) {
	home, _ := os.UserHomeDir()
	for spec, want := range map[string]Endpoint{
		"user@lab:Docs/a":   {Host: "lab", SSH: "user@lab", Path: "Docs/a/"},
		"user@lab:~/Docs/a": {Host: "lab", SSH: "user@lab", Path: "Docs/a/"},
		"lab:/mnt/x/":       {Host: "lab", SSH: "lab", Path: "/mnt/x/"},
		"user@lab:":         {Host: "lab", SSH: "user@lab", Path: "./"},
		"~/Music/backup":    {Host: "me", Path: home + "/Music/backup/"},
		"/mnt/a:b/c":        {Host: "me", Path: "/mnt/a:b/c/"},
		"Music":             {Host: "me", Path: home + "/Music/"},
	} {
		got, err := parseBackup(spec, "me")
		if err != nil || got != want {
			t.Errorf("parseBackup(%q) = %+v, %v; want %+v", spec, got, err, want)
		}
	}
}

const testCfg = `
ignore = [".git"]

[[pc]]
name   = "a"
local  = "~/a"
remote = "${BS_LAB:-user@lab}:Docs/a"
ignore = ["*.tmp"]

[[lab]]
name   = "win"
local  = "/mnt/win/"
remote = "~/B"
`

func TestConfigPerMachine(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.toml")
	os.WriteFile(p, []byte(testCfg), 0o644)
	home, _ := os.UserHomeDir()

	t.Setenv("GZSYNC_SELF", "pc")
	c, err := loadConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	a := c.Backups[0]
	if len(c.Backups) != 1 || a.Src.Path != home+"/a/" || a.Dst.SSH != "user@lab" || a.Dst.Path != "Docs/a/" ||
		len(a.Ignore) != 2 || c.Edit != "nvim -d" {
		t.Fatalf("on pc: %+v", c.Backups)
	}

	t.Setenv("GZSYNC_SELF", "lab")
	if c, err = loadConfig(p); err != nil {
		t.Fatal(err)
	}
	w := c.Backups[0]
	if len(c.Backups) != 1 || w.Src.Path != "/mnt/win/" || !w.Dst.Local() || w.Dst.Path != home+"/B/" {
		t.Fatalf("on lab: %+v", c.Backups)
	}

	t.Setenv("GZSYNC_SELF", "elsewhere")
	if _, err := loadConfig(p); err == nil || !strings.Contains(err.Error(), "[[lab]], [[pc]]") {
		t.Fatalf("unknown machine should list the sections, got %v", err)
	}
}

func TestRepoConfigLoads(t *testing.T) {
	p := "../../config.toml"
	if _, err := os.Stat(p); err != nil {
		p = "../../config.toml.example"
	}
	var raw map[string]any
	if _, err := toml.DecodeFile(p, &raw); err != nil {
		t.Fatal(err)
	}
	n := 0
	for self, v := range raw {
		if _, ok := v.([]map[string]any); !ok {
			continue // edit, ignore
		}
		n++
		t.Setenv("GZSYNC_SELF", self)
		if _, err := loadConfig(p); err != nil {
			t.Fatalf("%s as %s: %v", p, self, err)
		}
	}
	if n == 0 {
		t.Fatal("no [[machine]] sections found")
	}
}

func TestConfigUnknownKeys(t *testing.T) {
	t.Setenv("GZSYNC_SELF", "pc")
	for name, body := range map[string]string{
		"typo in my tab":      "[[pc]]\nname='a'\nlocl='~/a'\nremote='~/b'\n",
		"typo in other's tab": "[[pc]]\nname='a'\nlocal='~/a'\nremote='~/b'\n[[lab]]\nname='x'\nremte='y'\n",
		"unknown top level":   "editor='vim'\n[[pc]]\nname='a'\nlocal='~/a'\nremote='~/b'\n",
	} {
		p := filepath.Join(t.TempDir(), "c.toml")
		os.WriteFile(p, []byte(body), 0o644)
		if _, err := loadConfig(p); err == nil {
			t.Errorf("%s: expected an error", name)
		} else {
			t.Logf("%s: %v", name, err)
		}
	}
}
