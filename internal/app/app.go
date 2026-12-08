// Package app is gzsync: review and sync backups, one tab per [[hostname]] entry in config.toml.
package app

import (
	"flag"
	"fmt"
	"os"
	"os/exec"

	tea "github.com/charmbracelet/bubbletea"
)

// Main runs gzsync. usage: gzsync [-c config.toml] [tab]
func Main() {
	cfgFlag := flag.String("c", "", "config file (default: $GZSYNC_CONFIG, config.toml next to the binary, or ~/.config/gzsync/)")
	flag.Parse()

	for _, dep := range []string{"rsync", "ssh"} {
		if _, err := exec.LookPath(dep); err != nil {
			fail("missing dependency: " + dep)
		}
	}
	path, err := findConfig(*cfgFlag)
	if err != nil {
		fail(err.Error())
	}
	cfg, err := loadConfig(path)
	if err != nil {
		fail(err.Error())
	}
	initSSH()

	var targets []string
	for _, b := range cfg.Backups {
		if !b.Dst.Local() {
			targets = append(targets, b.Dst.SSH)
		}
	}
	p := tea.NewProgram(newModel(cfg, flag.Arg(0)), tea.WithAltScreen(), tea.WithMouseCellMotion())
	_, err = p.Run()
	freeImages()
	closeSSH(targets)
	if err != nil {
		fail(err.Error())
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "gzsync:", msg)
	os.Exit(1)
}
