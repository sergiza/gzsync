package app

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// rsync -a keeps size+mtime, so synced files compare equal
type Entry struct {
	Size  int64 `json:"s"`
	Mtime int64 `json:"m"`
}

type Listing map[string]Entry

var (
	sshBase []string
	sockDir string
)

func initSSH() {
	sshBase = []string{"-o", "BatchMode=yes"}
	dir, err := os.MkdirTemp("", "gzsync-ssh-")
	if err != nil {
		return
	}
	sockDir = dir
	sshBase = append(sshBase,
		"-o", "ControlMaster=auto",
		"-o", "ControlPath="+filepath.Join(dir, "%C"),
		"-o", "ControlPersist=60")
}

func closeSSH(targets []string) {
	if sockDir == "" {
		return
	}
	for _, t := range targets {
		_ = exec.Command("ssh", append(append([]string{}, sshBase...), "-O", "exit", t)...).Run()
	}
	os.RemoveAll(sockDir)
}

func rsyncSSH() string { return "ssh " + strings.Join(sshBase, " ") }

func sshCommand(target, remoteCmd string) *exec.Cmd {
	return exec.Command("ssh", append(append([]string{}, sshBase...), target, remoteCmd)...)
}

func sshRun(target, remoteCmd string, stdin []byte) ([]byte, error) {
	out, _, err := sshRunStderr(target, remoteCmd, stdin)
	return out, err
}

func sshRunStderr(target, remoteCmd string, stdin []byte) ([]byte, string, error) {
	c := sshCommand(target, remoteCmd)
	if stdin != nil {
		c.Stdin = bytes.NewReader(stdin)
	}
	var stderr bytes.Buffer
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		return nil, stderr.String(), fmt.Errorf("ssh %s: %s", target, lastLine(stderr.String(), err.Error()))
	}
	return out, stderr.String(), nil
}

func shq(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func lastLine(s, fallback string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return fallback
}

func ignored(rel string, pats []string) bool {
	for _, p := range pats {
		if strings.Contains(p, "/") {
			if ok, _ := path.Match(p, rel); ok {
				return true
			}
			continue
		}
		for _, comp := range strings.Split(rel, "/") {
			if ok, _ := path.Match(p, comp); ok {
				return true
			}
		}
	}
	return false
}

// unreadable entries (e.g. Windows-invalid names on CIFS) go to skipped
func listLocal(root string, ign []string) (out Listing, skipped []string, err error) {
	st, err := os.Stat(root)
	if err != nil {
		return nil, nil, err
	}
	if !st.IsDir() {
		return nil, nil, fmt.Errorf("not a directory")
	}
	out = Listing{}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(root, p)
		rel = filepath.ToSlash(rel)
		if err != nil {
			if rel == "." {
				return err
			}
			skipped = append(skipped, rel)
			if d == nil || d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if rel == "." {
			return nil
		}
		if ignored(rel, ign) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			skipped = append(skipped, rel)
			return nil
		}
		out[rel] = Entry{info.Size(), info.ModTime().Unix()}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return out, skipped, nil
}

// find exits 1 past unreadable folders and names them on stderr
func listRemote(host, root string, ign []string) (out Listing, skipped []string, err error) {
	q := shq(root)
	cmd := fmt.Sprintf(`test -d %s || { echo "no such directory" >&2; exit 3; }; LC_ALL=C find %s -type f -printf '%%P\0%%s\0%%T@\0'; s=$?; [ $s -le 1 ] || exit $s`, q, q)
	raw, stderr, err := sshRunStderr(host, cmd, nil)
	if err != nil {
		return nil, nil, err
	}
	prefix := "find: '" + root
	for _, line := range strings.Split(stderr, "\n") {
		if p, ok := strings.CutPrefix(line, prefix); ok {
			if i := strings.LastIndex(p, "': "); i >= 0 {
				skipped = append(skipped, p[:i])
			}
		}
	}
	out = Listing{}
	f := strings.Split(string(raw), "\x00")
	for i := 0; i+2 < len(f); i += 3 {
		size, err1 := strconv.ParseInt(f[i+1], 10, 64)
		secs, _, _ := strings.Cut(f[i+2], ".")
		mt, err2 := strconv.ParseInt(secs, 10, 64)
		if err1 != nil || err2 != nil {
			return nil, nil, fmt.Errorf("bad find output near %q", f[i])
		}
		if !ignored(f[i], ign) {
			out[f[i]] = Entry{size, mt}
		}
	}
	return out, skipped, nil
}

type Choice int

const (
	None   Choice = iota
	Local         // push (or delete on backup)
	Remote        // pull (or delete locally)
	Skip
)

type Item struct {
	Path    string
	L, R    *Entry // nil = not there
	Suggest Choice

	Choice    Choice
	Confirmed bool
}

func (it *Item) Newer() Choice {
	switch {
	case it.L == nil || it.R == nil || it.L.Mtime == it.R.Mtime:
		return None
	case it.L.Mtime > it.R.Mtime:
		return Local
	}
	return Remote
}

func (it *Item) Action() string {
	switch it.Choice {
	case Local:
		if it.L == nil {
			return "del remote"
		}
		return "push"
	case Remote:
		if it.R == nil {
			return "del local"
		}
		return "pull"
	case Skip:
		return "skip"
	}
	return "?"
}

func get(l Listing, p string) *Entry {
	if e, ok := l[p]; ok {
		return &e
	}
	return nil
}

func same(a, b *Entry) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func diffItems(L, R Listing) []*Item {
	set := map[string]struct{}{}
	for p := range L {
		set[p] = struct{}{}
	}
	for p := range R {
		set[p] = struct{}{}
	}
	paths := make([]string, 0, len(set))
	for p := range set {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	var items []*Item
	for _, p := range paths {
		l, r := get(L, p), get(R, p)
		if same(l, r) {
			continue
		}
		it := &Item{Path: p, L: l, R: r}
		switch {
		case r == nil:
			it.Suggest = Local
		case l == nil:
			it.Suggest = Remote
		default:
			it.Suggest = it.Newer()
		}
		it.Choice = it.Suggest
		items = append(items, it)
	}
	// by folder, so the list can show each folder once
	sort.SliceStable(items, func(i, j int) bool {
		di, dj := path.Dir(items[i].Path), path.Dir(items[j].Path)
		if di != dj {
			return di < dj
		}
		return items[i].Path < items[j].Path
	})
	return items
}

type ScanResult struct {
	Items   []*Item
	Err     error
	Warn    string // one side empty (unmounted?): no picks, no bulk ops
	Skipped []string
	NL      int
	NR      int
}

func scanBackup(b Backup) ScanResult {
	var (
		L, R       Listing
		ls, rs     []string
		lerr, rerr error
		wg         sync.WaitGroup
	)
	wg.Add(2)
	go func() { defer wg.Done(); L, ls, lerr = b.Src.List(b.Ignore) }()
	go func() { defer wg.Done(); R, rs, rerr = b.Dst.List(b.Ignore) }()
	wg.Wait()
	if err := errors.Join(lerr, rerr); err != nil {
		return ScanResult{Err: err}
	}
	// left out of BOTH sides, or its contents would look deletable on the other
	skipped := append(ls, rs...)
	sort.Strings(skipped)
	for _, l := range []Listing{L, R} {
		for p := range l {
			for _, s := range skipped {
				if p == s || strings.HasPrefix(p, s+"/") {
					delete(l, p)
					break
				}
			}
		}
	}
	res := ScanResult{Items: diffItems(L, R), NL: len(L), NR: len(R), Skipped: skipped}
	switch {
	case len(L) == 0 && len(R) > 0:
		res.Warn = "local side is EMPTY (not mounted?) — no picks, bulk keys disabled"
	case len(R) == 0 && len(L) > 0:
		res.Warn = "remote side is EMPTY — no picks, bulk keys disabled"
	}
	if res.Warn != "" {
		for _, it := range res.Items {
			it.Suggest, it.Choice = None, None
		}
	}
	return res
}
