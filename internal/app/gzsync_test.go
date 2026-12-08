package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fake ssh: drops the options and host, runs the command in $FAKE_REMOTE_HOME
const fakeSSH = `#!/bin/sh
while [ "$1" = "-o" ]; do shift 2; done
shift
cd "$FAKE_REMOTE_HOME" && HOME="$FAKE_REMOTE_HOME" exec sh -c "$*"
`

func env(t *testing.T) (tmp, rhome string) {
	tmp = t.TempDir()
	bin := filepath.Join(tmp, "bin")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "ssh"), []byte(fakeSSH), 0o755)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	rhome = filepath.Join(tmp, "rhome")
	os.MkdirAll(rhome, 0o755)
	t.Setenv("FAKE_REMOTE_HOME", rhome)
	initSSH()
	dir := sockDir
	t.Cleanup(func() { sockDir = dir; closeSSH([]string{"fake"}) })
	return
}

func backup(t *testing.T, local, dst string) Backup {
	t.Helper()
	b := Backup{Name: "t", Ignore: []string{".git"}, Src: Endpoint{Host: "me", Path: slash(local)}}
	var err error
	if b.Dst, err = parseBackup(dst, "me"); err != nil {
		t.Fatal(err)
	}
	return b
}

func setup(t *testing.T) (Backup, string, string) {
	tmp, rhome := env(t)
	local := filepath.Join(tmp, "local") + "/"
	remote := filepath.Join(rhome, "Docs", "my stuff") + "/"
	os.MkdirAll(local, 0o755)
	os.MkdirAll(remote, 0o755)
	return backup(t, local, "fake:~/Docs/my stuff/"), local, remote
}

var tick = time.Now().Add(-time.Hour)

func put(t *testing.T, root, rel, body string) {
	p := filepath.Join(root, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	tick = tick.Add(time.Minute) // distinct mtimes
	os.Chtimes(p, tick, tick)
}

func read(root, rel string) string {
	b, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		return "<absent>"
	}
	return string(b)
}

func byPath(res ScanResult) map[string]*Item {
	m := map[string]*Item{}
	for _, it := range res.Items {
		m[it.Path] = it
	}
	return m
}

func mustScan(t *testing.T, b Backup) ScanResult {
	t.Helper()
	res := scanBackup(b)
	if res.Err != nil {
		t.Fatal(res.Err)
	}
	return res
}

func TestFlow(t *testing.T) {
	b, L, R := setup(t)

	put(t, L, "same.md", "x")
	copyFile(t, L, R, "same.md")
	put(t, L, "only-local.md", "a")
	put(t, R, "sub dir/only-remote.md", "b")
	put(t, L, ".git/HEAD", "ignored")

	res := mustScan(t, b)
	got := byPath(res)
	if len(got) != 2 || got["only-local.md"].Suggest != Local || got["sub dir/only-remote.md"].Suggest != Remote {
		t.Fatalf("first scan: %+v", got)
	}
	for _, it := range res.Items {
		if it.Confirmed {
			t.Fatal("nothing may start confirmed")
		}
	}

	if _, err := applyLog(b, res.Items); err != nil {
		t.Fatal(err)
	}
	if read(R, "only-local.md") != "<absent>" {
		t.Fatal("applied an unconfirmed pick")
	}

	for _, it := range res.Items {
		it.Confirmed = true
	}
	if out, err := applyLog(b, res.Items); err != nil {
		t.Fatal(err, out)
	}
	if res = mustScan(t, b); len(res.Items) != 0 {
		t.Fatalf("expected in sync, got %d items", len(res.Items))
	}

	put(t, L, "same.md", "edited locally")
	os.Remove(filepath.Join(R, "only-local.md"))
	put(t, R, "sub dir/only-remote.md", "b2")
	put(t, L, "sub dir/only-remote.md", "b-local")
	put(t, L, "tie.md", "aa")
	copyFile(t, L, R, "tie.md")
	os.WriteFile(filepath.Join(R, "tie.md"), []byte("bbbb"), 0o644)
	st, _ := os.Stat(filepath.Join(L, "tie.md"))
	os.Chtimes(filepath.Join(R, "tie.md"), st.ModTime(), st.ModTime())
	got = byPath(mustScan(t, b))

	check := func(p string, sug Choice, act string) {
		t.Helper()
		it := got[p]
		if it == nil || it.Suggest != sug || it.Action() != act {
			t.Fatalf("%s: got %+v (action %s)", p, it, it.Action())
		}
	}
	check("same.md", Local, "push")
	check("only-local.md", Local, "push")
	check("sub dir/only-remote.md", Local, "push")
	check("tie.md", None, "?") // same mtime, other size

	got["only-local.md"].Choice = Remote
	got["sub dir/only-remote.md"].Choice = Remote
	got["tie.md"].Choice = Skip
	var items []*Item
	for _, it := range got {
		it.Confirmed = true
		items = append(items, it)
	}
	if out, err := applyLog(b, items); err != nil {
		t.Fatal(err, out)
	}
	if read(R, "same.md") != "edited locally" || read(L, "only-local.md") != "<absent>" ||
		read(L, "sub dir/only-remote.md") != "b2" || read(L, "tie.md") != "aa" || read(R, "tie.md") != "bbbb" {
		t.Fatal("apply results wrong")
	}
	if res = mustScan(t, b); len(res.Items) != 1 || res.Items[0].Path != "tie.md" {
		t.Fatalf("expected only the skipped tie.md left, got %+v", byPath(res))
	}
}

func TestNoTraces(t *testing.T) {
	b, L, R := setup(t)
	put(t, L, "a.md", "a")
	put(t, R, "b.md", "b")
	res := mustScan(t, b)
	for _, it := range res.Items {
		it.Confirmed = true
	}
	if out, err := applyLog(b, res.Items); err != nil {
		t.Fatal(err, out)
	}
	if sockDir == "" {
		t.Fatal("expected a socket dir")
	}
	closeSSH([]string{"fake"})
	if _, err := os.Stat(sockDir); !os.IsNotExist(err) {
		t.Fatal("socket dir left behind")
	}
	home, _ := os.UserHomeDir()
	for _, d := range []string{".local/state/gzsync", ".cache/gzsync", ".local/share/gzsync"} {
		if _, err := os.Stat(filepath.Join(home, d)); !os.IsNotExist(err) {
			t.Errorf("~/%s exists", d)
		}
	}
}

func TestEmptySideIsRefused(t *testing.T) {
	b, L, R := setup(t)
	put(t, L, "a.md", "a")
	copyFile(t, L, R, "a.md")
	os.Remove(filepath.Join(L, "a.md"))
	res := mustScan(t, b)
	if res.Warn == "" || res.Items[0].Choice != None {
		t.Fatalf("empty local side must give no picks: %+v", res)
	}
}

func TestMissingRemoteDir(t *testing.T) {
	b, _, _ := setup(t)
	b.Dst.Path = "nope/"
	if res := scanBackup(b); res.Err == nil || !strings.Contains(res.Err.Error(), "no such directory") {
		t.Fatalf("want missing-dir error, got %v", res.Err)
	}
}

func copyFile(t *testing.T, from, to, rel string) {
	src := filepath.Join(from, rel)
	st, _ := os.Stat(src)
	put(t, to, rel, read(from, rel))
	os.Chtimes(filepath.Join(to, rel), st.ModTime(), st.ModTime())
}

func roundTrip(t *testing.T, b Backup, S, B string) {
	t.Helper()
	put(t, S, "keep.md", "k")
	copyFile(t, S, B, "keep.md")
	put(t, S, "gone.md", "g")
	copyFile(t, S, B, "gone.md")
	mustScan(t, b)
	put(t, S, "dir/new.md", "n")
	put(t, B, "keep.md", "k2")
	os.Remove(filepath.Join(S, "gone.md"))
	res := mustScan(t, b)
	for _, it := range res.Items {
		if it.Path == "gone.md" {
			if it.Suggest != Remote {
				t.Fatalf("gone.md: %+v", it)
			}
			it.Choice = Local
		}
		it.Confirmed = true
	}
	if out, err := applyLog(b, res.Items); err != nil {
		t.Fatal(err, out)
	}
	if read(B, "dir/new.md") != "n" || read(S, "keep.md") != "k2" || read(B, "gone.md") != "<absent>" {
		t.Fatal("round trip wrong")
	}
	if res = mustScan(t, b); len(res.Items) != 0 {
		t.Fatalf("not in sync: %+v", byPath(res))
	}
}

func TestBothLocal(t *testing.T) {
	tmp, _ := env(t)
	S, B := filepath.Join(tmp, "s")+"/", filepath.Join(tmp, "b")+"/"
	os.MkdirAll(S, 0o755)
	os.MkdirAll(B, 0o755)
	roundTrip(t, backup(t, S, B), S, B)
}

func TestRemoteRoundTrip(t *testing.T) {
	b, S, B := setup(t)
	roundTrip(t, b, S, B)
}

func TestRemoteReadWrite(t *testing.T) {
	_, rhome := env(t)
	os.MkdirAll(filepath.Join(rhome, "d"), 0o755)
	e, _ := parseBackup("fake:~/d", "me")
	if err := e.Write("it's.md", []byte("hi")); err != nil {
		t.Fatal(err)
	}
	if b, err := e.Read("it's.md"); err != nil || string(b) != "hi" {
		t.Fatalf("%q %v", b, err)
	}
}

func TestEditOneSided(t *testing.T) {
	tmp, rhome := env(t)
	b := backup(t, filepath.Join(tmp, "local"), "fake:~/bk")
	put(t, filepath.Join(rhome, "bk"), "deep/dir/n.md", "from backup")
	msg := editCmd(0, b, Item{Path: "deep/dir/n.md", R: &Entry{}})().(editReady)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	defer os.RemoveAll(msg.dir)
	if read(filepath.Dir(msg.right), filepath.Base(msg.right)) != "from backup" || read(filepath.Dir(msg.left), filepath.Base(msg.left)) != "" {
		t.Fatal("sides not prepared")
	}
	if err := msg.writeBack(); err != nil {
		t.Fatal(err)
	}
	if read(b.Src.Path, "deep/dir/n.md") != "<absent>" {
		t.Fatal("created a file from an empty save")
	}
	os.WriteFile(msg.left, []byte("kept part"), 0o644)
	if err := msg.writeBack(); err != nil {
		t.Fatal(err)
	}
	if read(b.Src.Path, "deep/dir/n.md") != "kept part" {
		t.Fatal("local not written")
	}
}

func TestUnreadableLeftOut(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can read anything")
	}
	b, L, R := setup(t)
	put(t, L, "ok.md", "1")
	put(t, L, "locked/a.md", "x")
	put(t, R, "locked/a.md", "x")
	put(t, R, "locked/b.md", "only backup")
	put(t, R, "rlocked/c.md", "y")
	put(t, L, "rlocked/c.md", "y2")
	os.Chmod(filepath.Join(L, "locked"), 0)
	os.Chmod(filepath.Join(R, "rlocked"), 0)
	defer os.Chmod(filepath.Join(L, "locked"), 0o755)
	defer os.Chmod(filepath.Join(R, "rlocked"), 0o755)

	res := mustScan(t, b)
	if len(res.Skipped) != 2 || res.Skipped[0] != "locked" || res.Skipped[1] != "rlocked" {
		t.Fatalf("skipped: %q", res.Skipped)
	}
	if len(res.Items) != 1 || res.Items[0].Path != "ok.md" {
		t.Fatalf("items: %+v", byPath(res))
	}
}

func applyLog(b Backup, items []*Item) (string, error) {
	var sb strings.Builder
	err := applyBackup(b, items, &sb)
	return sb.String(), err
}

// rsync exits 24 here but does delete the file
func TestDeleteInMissingFolder(t *testing.T) {
	b, L, R := setup(t)
	put(t, L, "keep.md", "k")
	put(t, R, "only here/gone.md", "g")
	res := mustScan(t, b)
	for _, it := range res.Items {
		it.Choice, it.Confirmed = Local, true
	}
	if out, err := applyLog(b, res.Items); err != nil {
		t.Fatal(err, out)
	}
	if read(R, "only here/gone.md") != "<absent>" || read(R, "keep.md") != "k" {
		t.Fatal("not applied")
	}
}
