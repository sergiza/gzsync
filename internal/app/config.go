package app

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

type Backup struct {
	Name       string   `toml:"name"`
	LocalSpec  string   `toml:"local"`
	RemoteSpec string   `toml:"remote"` // "user@host:path" or a local path
	Ignore     []string `toml:"ignore"`

	Src, Dst Endpoint `toml:"-"`
}

type Config struct {
	Edit    string
	Ignore  []string
	Self    string // hostname = which [[section]] we use
	Backups []Backup
}

func findConfig(flagPath string) (string, error) {
	for _, p := range []string{flagPath, os.Getenv("GZSYNC_CONFIG")} {
		if p != "" {
			return p, nil
		}
	}
	var cands []string
	if exe, err := os.Executable(); err == nil {
		if exe, err = filepath.EvalSymlinks(exe); err == nil {
			cands = append(cands, filepath.Join(filepath.Dir(exe), "config.toml"))
		}
	}
	if dir, err := os.UserConfigDir(); err == nil {
		cands = append(cands, filepath.Join(dir, "gzsync", "config.toml"))
	}
	for _, c := range cands {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("no config.toml found (tried %s)", strings.Join(cands, ", "))
}

func selfName() string {
	if s := os.Getenv("GZSYNC_SELF"); s != "" {
		return s
	}
	h, _ := os.Hostname()
	h, _, _ = strings.Cut(h, ".")
	return h
}

// unset without a default is an error: "$DOCS/x" must never become "/x"
func expand(s string) (string, error) {
	var missing []string
	out := os.Expand(s, func(v string) string {
		name, def, hasDef := strings.Cut(v, ":-")
		if val, ok := os.LookupEnv(name); ok && val != "" {
			return val
		}
		if hasDef {
			return def
		}
		missing = append(missing, name)
		return ""
	})
	if len(missing) > 0 {
		return "", fmt.Errorf("%q: unset environment variable %s", s, strings.Join(missing, ", "))
	}
	return out, nil
}

func expandAll(ps ...*string) error {
	for _, p := range ps {
		v, err := expand(*p)
		if err != nil {
			return err
		}
		*p = v
	}
	return nil
}

func slash(p string) string { return strings.TrimSuffix(p, "/") + "/" }

func localPath(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		p = strings.TrimPrefix(strings.TrimPrefix(p, "~"), "/")
	}
	if !filepath.IsAbs(p) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(home, p)
	}
	return slash(p), nil
}

func parseBackup(spec, self string) (Endpoint, error) {
	if target, rest, ok := strings.Cut(spec, ":"); ok && !strings.ContainsAny(target, "/~") {
		if target == "" {
			return Endpoint{}, fmt.Errorf("%q: want user@host:path", spec)
		}
		switch {
		case strings.HasPrefix(rest, "/"):
		case rest == "" || rest == "~" || rest == "~/":
			rest = "."
		default:
			rest = strings.TrimPrefix(rest, "~/")
		}
		host := target[strings.Index(target, "@")+1:]
		return Endpoint{Host: host, SSH: target, Path: slash(rest)}, nil
	}
	p, err := localPath(spec)
	return Endpoint{Host: self, Path: p}, err
}

func loadConfig(path string) (*Config, error) {
	var raw map[string]toml.Primitive
	md, err := toml.DecodeFile(path, &raw)
	if err != nil {
		return nil, err
	}
	c := Config{Self: selfName()}
	if p, ok := raw["edit"]; ok {
		if err := md.PrimitiveDecode(p, &c.Edit); err != nil {
			return nil, fmt.Errorf("edit: %w", err)
		}
	}
	if p, ok := raw["ignore"]; ok {
		if err := md.PrimitiveDecode(p, &c.Ignore); err != nil {
			return nil, fmt.Errorf("ignore: %w", err)
		}
	}
	if c.Edit == "" {
		c.Edit = "nvim -d"
	}
	if err := expandAll(&c.Edit); err != nil {
		return nil, err
	}
	if len(strings.Fields(c.Edit)) == 0 {
		return nil, fmt.Errorf("edit: empty command")
	}

	// decode every machine's section (not just ours) so typos anywhere are caught
	sections := map[string][]Backup{}
	for k, p := range raw {
		if k == "edit" || k == "ignore" {
			continue
		}
		if md.Type(k) != "ArrayHash" {
			return nil, fmt.Errorf("%s: unknown key: %s", path, k)
		}
		var bs []Backup
		if err := md.PrimitiveDecode(p, &bs); err != nil {
			return nil, fmt.Errorf("%s: [[%s]]: %w", path, k, err)
		}
		sections[k] = bs
	}
	if u := md.Undecoded(); len(u) > 0 {
		keys := make([]string, len(u))
		for i, k := range u {
			keys[i] = k.String()
		}
		return nil, fmt.Errorf("%s: unknown key(s): %s", path, strings.Join(keys, ", "))
	}
	bs, ok := sections[c.Self]
	if !ok {
		var machines []string
		for k := range sections {
			machines = append(machines, "[["+k+"]]")
		}
		sort.Strings(machines)
		return nil, fmt.Errorf("%s has no [[%s]] tabs (it has %s); set $GZSYNC_SELF to use another",
			path, c.Self, strings.Join(machines, ", "))
	}
	c.Backups = bs

	seen := map[string]bool{}
	for i := range c.Backups {
		b := &c.Backups[i]
		b.Ignore = append(append([]string{}, c.Ignore...), b.Ignore...)
		fields := []*string{&b.Name, &b.LocalSpec, &b.RemoteSpec}
		for j := range b.Ignore {
			fields = append(fields, &b.Ignore[j])
		}
		if err := expandAll(fields...); err != nil {
			return nil, fmt.Errorf("[[%s]] #%d: %w", c.Self, i+1, err)
		}
		if b.Name == "" || b.LocalSpec == "" || b.RemoteSpec == "" {
			return nil, fmt.Errorf("[[%s]] #%d: name, local and remote are required", c.Self, i+1)
		}
		if strings.ContainsAny(b.Name, "/\\") || seen[b.Name] {
			return nil, fmt.Errorf("tab %q: name must be unique and contain no slashes", b.Name)
		}
		seen[b.Name] = true
		lp, err := localPath(b.LocalSpec)
		if err != nil {
			return nil, err
		}
		b.Src = Endpoint{Host: c.Self, Path: lp}
		if b.Dst, err = parseBackup(b.RemoteSpec, c.Self); err != nil {
			return nil, fmt.Errorf("tab %q: remote %w", b.Name, err)
		}
	}
	if len(c.Backups) == 0 {
		return nil, fmt.Errorf("[[%s]] has no tabs", c.Self)
	}
	return &c, nil
}
