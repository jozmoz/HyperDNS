package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"jozmozdns/internal/control"
)

const service = "JozmozDNS.service"
const unit = "jozmozdns-update.service"
const stateFile = ".update-status.json"

type Progress struct {
	ID      string `json:"id"`
	Target  string `json:"target"`
	Phase   string `json:"phase"`
	Message string `json:"message"`
}

func installation() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	return installationAt(path)
}

func installationAt(path string) (string, error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return "", errors.New("automatic installation requires a Linux systemd installation running as root")
	}
	path, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	switch path {
	case "/opt/JozmozDNS/jozmozdns", "/opt/JozmozDNS/JozmozDNS", "/opt/jozmozdns/jozmozdns", "/opt/jozmozdns/JozmozDNS":
	default:
		return "", errors.New("automatic installation is only available for the installed JozmozDNS service")
	}
	for _, name := range []string{"systemctl", "systemd-run"} {
		if _, err := exec.LookPath(name); err != nil {
			return "", errors.New("systemctl and systemd-run must be available")
		}
	}
	return path, nil
}

func Status() Progress {
	var state Progress
	if path, err := installation(); err == nil {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(path), stateFile))
		if err == nil {
			if json.Unmarshal(b, &state) != nil {
				return Progress{}
			}
			// A reboot can interrupt the transient unit. An old state file
			// must not disable the dashboard controls indefinitely.
			if state.Phase != "installed" && state.Phase != "failed" {
				if start, err := strconv.ParseInt(state.ID, 10, 64); err == nil && time.Since(time.Unix(0, start)) > 8*time.Minute {
					state.Phase = "failed"
					state.Message = "Update interrupted. Check the running version and service status."
				}
			}
		}
	}
	return state
}

func writeAtomic(path string, data []byte) error {
	return writeFileAtomic(path, data, 0600)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".update-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Chmod(mode)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Start asks systemd to own the job outside the daemon's cgroup. The fixed
// transient unit name serializes requests from the web and both consoles.
func Start(ctx context.Context, tag string, wait bool) (string, error) {
	if _, err := parseTag(tag); err != nil {
		return "", err
	}
	path, err := installation()
	if err != nil {
		return "", err
	}
	id := strconv.FormatInt(time.Now().UnixNano(), 10)
	args := []string{"--quiet", "--collect", "--unit=" + unit, "--property=Type=exec"}
	if wait {
		args = append(args, "--wait", "--pipe")
	}
	args = append(args, path, "update-worker", tag, id)
	if !wait {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, "systemd-run", args...)
	if err := cmd.Run(); err != nil {
		if state := Status(); state.ID == id && state.Phase == "failed" {
			return "", errors.New(state.Message)
		}
		return "", errors.New("update job unavailable or already running. See journalctl -u " + unit)
	}
	return id, nil
}

func runningBinary(ctx context.Context, path string) bool {
	b, err := exec.CommandContext(ctx, "systemctl", "show", service, "--property=MainPID", "--value").Output()
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 1 {
		return false
	}
	target, err := os.Stat(path)
	if err != nil {
		return false
	}
	live, err := os.Stat(fmt.Sprintf("/proc/%d/exe", pid))
	return err == nil && os.SameFile(target, live)
}

func restartHealthy(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, "systemctl", "restart", service).Run(); err != nil {
		return fmt.Errorf("service restart: %w", err)
	}
	client := control.NewClient(control.DefaultSocketPath)
	good := 0
	for ctx.Err() == nil {
		time.Sleep(1 * time.Second)
		probe, stop := context.WithTimeout(ctx, 2*time.Second)
		_, err := client.Status(probe)
		healthy := err == nil && runningBinary(probe, path)
		stop()
		if healthy {
			good++
			if good >= 3 {
				return nil
			}
		} else {
			good = 0
		}
	}
	return errors.New("service failed its post-update health check")
}

// Preserve the exact running inode and the installer's symlinks. Only the
// daemon is switched here. User configuration and data stay in place.
func replace(path, staged string, restart func(string) error) error {
	previous := path + ".previous"
	tmp := staged + ".old"
	if err := os.Link(path, tmp); err != nil {
		return fmt.Errorf("backup failed: %w", err)
	}
	defer os.Remove(tmp)
	if err := os.Rename(tmp, previous); err != nil {
		return err
	}
	if err := os.Rename(staged, path); err != nil {
		return err
	}
	if err := restart(path); err != nil {
		if rollback := os.Rename(previous, path); rollback != nil {
			return fmt.Errorf("%v. Restore %s manually: %w", err, previous, rollback)
		}
		if rollback := restart(path); rollback != nil {
			return fmt.Errorf("%v. Previous binary restored but restart failed: %w", err, rollback)
		}
		return fmt.Errorf("%v. Previous version restored", err)
	}
	return nil
}

// RunWorker re-checks the latest release and the live systemd target itself.
// No path, URL or digest is accepted from a request or a CLI argument.
func RunWorker(tag, id string) (result error) {
	path, err := installation()
	if err != nil {
		return err
	}
	if _, err := strconv.ParseInt(id, 10, 64); err != nil || os.Getenv("INVOCATION_ID") == "" {
		return errors.New("use the update command")
	}
	if _, err := parseTag(tag); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	report := func(phase, msg string) error {
		data, _ := json.Marshal(Progress{ID: id, Target: tag, Phase: phase, Message: msg})
		return writeAtomic(filepath.Join(dir, stateFile), data)
	}
	if err := report("checking", "Checking the release and running service"); err != nil {
		return err
	}
	defer func() {
		if result != nil {
			_ = report("failed", result.Error())
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	if !runningBinary(ctx, path) {
		return errors.New("service is stopped or uses a different executable")
	}
	r, err := Check(ctx)
	if err != nil {
		return err
	}
	if !r.Available || !r.Installable || tag != r.Latest {
		return errors.New("release changed or is unavailable. Check again")
	}
	if err := report("downloading", "Downloading and verifying "+tag); err != nil {
		return err
	}
	staged, err := stage(ctx, github, r, dir)
	if err != nil {
		return err
	}
	defer os.Remove(staged)
	probe, stop := context.WithTimeout(ctx, 8*time.Second)
	out, err := exec.CommandContext(probe, staged, "-version").Output()
	stop()
	fields := strings.Fields(string(out))
	if err != nil || len(fields) < 2 || fields[0] != "JozmozDNS" || fields[1] != tag {
		return errors.New("the downloaded daemon failed version verification")
	}
	if !runningBinary(ctx, path) {
		return errors.New("the service changed while downloading. No files were replaced")
	}
	if err := report("restarting", "Restarting and checking "+tag); err != nil {
		return err
	}
	if err := replace(path, staged, restartHealthy); err != nil {
		return err
	}
	return report("installed", finishInstall(path, tag))
}

func finishInstall(path, tag string) string {
	// Keep the optional offline-bundle sidecar in sync with the verified binary.
	dir := filepath.Dir(path)
	msg := "Installed " + tag
	if err := refreshMenu(path, "/usr/local/bin/jozmozdns"); err != nil {
		msg += ". Could not update the console: " + err.Error()
	}
	meta := filepath.Join(dir, "version.json")
	if b, err := os.ReadFile(meta); err == nil {
		var v map[string]any
		if json.Unmarshal(b, &v) == nil && v != nil {
			v["version"] = strings.TrimPrefix(tag, "v")
			v["channel"] = ""
			updated, _ := json.MarshalIndent(v, "", "  ")
			if err := writeAtomic(meta, updated); err != nil {
				msg += ". Could not refresh version.json"
			}
		}
	}
	return msg
}
