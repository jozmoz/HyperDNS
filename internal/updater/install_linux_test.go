//go:build linux

package updater

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestRunningServiceChecksActualExecutable(t *testing.T) {
	dir := t.TempDir()
	ctl := filepath.Join(dir, "systemctl")
	stub := fmt.Sprintf("#!/bin/sh\n[ \"$1 $2\" = 'show JozmozDNS.service' ] || exit 1\necho %d\n", os.Getpid())
	if err := os.WriteFile(ctl, []byte(stub), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	path, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !runningBinary(context.Background(), path) || runningBinary(context.Background(), ctl) {
		t.Fatal("failed to distinguish the running inode")
	}
}

func TestOnlyRefreshInstalledShellConsole(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "daemon")
	menu := filepath.Join(dir, "menu")
	script := "#!/bin/sh\n[ \"$1\" = print-menu ] || exit 1\nprintf '#!/usr/bin/env bash\\n# update-interactive\\n'\n"
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	old := []byte("#!/usr/bin/env bash\nupdate_JozmozDNS() { :; }\n")
	if err := os.WriteFile(menu, old, 0755); err != nil {
		t.Fatal(err)
	}
	if err := refreshMenu(path, menu); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(menu + ".previous"); string(data) != string(old) {
		t.Fatal("lost previous console")
	}
	if data, _ := os.ReadFile(menu); string(data) != "#!/usr/bin/env bash\n# update-interactive\n" {
		t.Fatal("console not replaced")
	}
	link := filepath.Join(dir, "jmdns")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if err := refreshMenu(path, link); err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(link); target != path {
		t.Fatal("offline symlink changed")
	}
}
