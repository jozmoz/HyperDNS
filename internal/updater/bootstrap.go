package updater

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"jozmozdns/internal/version"
)

// Online installs use a shell menu. Offline installs link directly to the
// daemon. Preserve symlinks and any unrelated local executable.
func refreshMenu(path, menu string) error {
	info, err := os.Lstat(menu)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil
	}
	old, err := os.ReadFile(menu)
	if err != nil {
		return err
	}
	if !bytes.Contains(old, []byte("update_JozmozDNS()")) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, path, "print-menu").Output()
	if err != nil || !bytes.HasPrefix(data, []byte("#!/usr/bin/env bash")) || !bytes.Contains(data, []byte("update-interactive")) {
		return errors.New("new terminal menu unavailable")
	}
	if bytes.Equal(old, data) {
		return nil
	}
	if err := writeFileAtomic(menu+".previous", old, 0600); err != nil {
		return err
	}
	return writeFileAtomic(menu, data, 0755)
}

// Bootstrap is only used by scripts/update.sh. The script starts the verified
// new release inside a private staging directory under the existing install.
// Reuse the regular updater's activation, health probes and rollback.
func Bootstrap() error {
	if os.Getenv("INVOCATION_ID") == "" {
		return errors.New("use scripts/update.sh")
	}
	staged, err := os.Executable()
	if err != nil {
		return err
	}
	stageDir := filepath.Dir(staged)
	if !strings.HasPrefix(filepath.Base(stageDir), ".bootstrap-") || filepath.Base(staged) != "release" {
		return errors.New("use the verified staging script")
	}
	dir := filepath.Dir(stageDir)
	path, err := installationAt(filepath.Join(dir, "JozmozDNS"))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if filepath.Dir(path) != dir || !runningBinary(ctx, path) {
		return errors.New("expected the running JozmozDNS systemd service in the standard install directory")
	}
	output, err := exec.CommandContext(ctx, path, "-version").Output()
	fields := strings.Fields(string(output))
	if err != nil || len(fields) < 2 || fields[0] != "JozmozDNS" {
		return errors.New("could not identify the installed version")
	}
	tag := version.Display()
	upgrade, err := newer(tag, fields[1])
	if err != nil {
		return err
	}
	if fields[1] != tag {
		if !upgrade {
			return errors.New("a newer version is already installed")
		}
		if err := replace(path, staged, restartHealthy); err != nil {
			return err
		}
	}
	fmt.Println(finishInstall(path, tag))
	return nil
}
