package app

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
)

type Endpoint struct {
	Host string
	SSH  string // user@host, empty = this machine
	Path string // ends in "/"; remote paths may be relative to that home
}

func (e Endpoint) Local() bool    { return e.SSH == "" }
func (e Endpoint) String() string { return e.Host + ":" + e.Path }

func (e Endpoint) rsyncArg() string {
	if e.Local() {
		return e.Path
	}
	return e.SSH + ":" + e.Path
}

func (e Endpoint) List(ign []string) (Listing, []string, error) {
	var (
		l   Listing
		s   []string
		err error
	)
	if e.Local() {
		l, s, err = listLocal(e.Path, ign)
	} else {
		l, s, err = listRemote(e.SSH, e.Path, ign)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", e, err)
	}
	return l, s, nil
}

func (e Endpoint) Read(rel string) ([]byte, error) {
	if e.Local() {
		return os.ReadFile(e.Path + rel)
	}
	return sshRun(e.SSH, "cat -- "+shq(e.Path+rel), nil)
}

func (e Endpoint) ReadHead(rel string, n int64) ([]byte, error) {
	if !e.Local() {
		return sshRun(e.SSH, fmt.Sprintf("head -c %d -- %s", n, shq(e.Path+rel)), nil)
	}
	f, err := os.Open(e.Path + rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, n))
}

func (e Endpoint) Write(rel string, data []byte) error {
	p := e.Path + rel
	if e.Local() {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, data, 0o644)
	}
	_, err := sshRun(e.SSH, "mkdir -p -- "+shq(path.Dir(p))+" && cat > "+shq(p), data)
	return err
}

// transfer makes `to` match `from` for files (missing on `from` = deleted on `to`)
func transfer(files []string, from, to Endpoint, out io.Writer) error {
	// -I: transfer even if size+mtime match
	args := []string{"-aIsh", "--itemize-changes", "--info=progress2", "--from0", "--files-from=-", "--delete-missing-args"}
	var cmd *exec.Cmd
	switch {
	case from.Local() && to.Local():
		cmd = exec.Command("rsync", append(args, from.Path, to.Path)...)
	default:
		cmd = exec.Command("rsync", append(args, "-e", rsyncSSH(), from.rsyncArg(), to.rsyncArg())...)
	}
	cmd.Stdin = strings.NewReader(strings.Join(files, "\x00") + "\x00")
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	// 24 "vanished": rsync's report for deletes in folders the sender lacks; they still happen
	if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 24 {
		fmt.Fprintln(out, yellow.Render("note: rsync exit 24 (vanished files) — deletes in folders missing on the sending side; the rescan shows anything left"))
		return nil
	}
	return err
}
