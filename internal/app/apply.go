package app

import (
	"fmt"
	"io"
	"strings"
)

// applyBackup: one rsync for the confirmed pushes, one for the pulls
func applyBackup(b Backup, items []*Item, out io.Writer) error {
	var push, pull []string
	for _, it := range items {
		if !it.Confirmed {
			continue
		}
		switch it.Choice {
		case Local:
			push = append(push, it.Path)
		case Remote:
			pull = append(pull, it.Path)
		}
	}
	var errs []string
	if len(push) > 0 {
		fmt.Fprintf(out, "── push %d → %s\n", len(push), b.Dst)
		if err := transfer(push, b.Src, b.Dst, out); err != nil {
			errs = append(errs, "push: "+err.Error())
		}
	}
	if len(pull) > 0 {
		fmt.Fprintf(out, "── pull %d → %s\n", len(pull), b.Src)
		if err := transfer(pull, b.Dst, b.Src, out); err != nil {
			errs = append(errs, "pull: "+err.Error())
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}
