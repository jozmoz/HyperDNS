// Package updater installs stable releases from the fixed HyperDNS repository.
// Callers can confirm a version, never supply a download URL, path or command.
package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"jozmozdns/internal/version"
)

const (
	repo        = "jozmoz/HyperDNS"
	latestURL   = "https://api.github.com/repos/" + repo + "/releases/latest"
	releaseBase = "https://github.com/" + repo + "/releases/"
	maxBinary   = 128 << 20
)

type Release struct {
	Current     string `json:"current"`
	Latest      string `json:"latest"`
	Available   bool   `json:"available"`
	URL         string `json:"url"`
	Installable bool   `json:"installable"`
	Reason      string `json:"reason,omitempty"`
	asset       string
	size        int64
	digest      string
}

type metadata struct {
	Tag        string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Assets     []struct {
		Name   string `json:"name"`
		Size   int64  `json:"size"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

func parseTag(tag string) ([3]uint64, error) {
	var v [3]uint64
	parts := strings.Split(strings.TrimPrefix(tag, "v"), ".")
	invalid := errors.New("expected a stable vMAJOR.MINOR.PATCH tag")
	if !strings.HasPrefix(tag, "v") || len(parts) != 3 {
		return v, invalid
	}
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 32)
		if err != nil || strconv.FormatUint(n, 10) != part {
			return v, invalid
		}
		v[i] = n
	}
	return v, nil
}

func newer(latest, current string) (bool, error) {
	a, err := parseTag(latest)
	if err != nil {
		return false, err
	}
	base, _, candidate := strings.Cut(current, "-")
	b, err := parseTag(base)
	if err != nil {
		return false, err
	}
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i], nil
		}
	}
	return candidate, nil
}

var github = &http.Client{
	Timeout: 3 * time.Minute,
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) < 5 && req.URL.Scheme == "https" && req.URL.User == nil {
			switch req.URL.Host {
			case "github.com", "api.github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
				return nil
			}
		}
		return errors.New("unexpected GitHub redirect")
	},
}

func get(ctx context.Context, client *http.Client, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "HyperDNS-updater/"+version.Display())
	res, err := client.Do(req)
	if err != nil {
		return nil, errors.New("could not reach GitHub over HTTPS. Check DNS and outbound connectivity")
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("GitHub returned HTTP %d", res.StatusCode)
	}
	return res.Body, nil
}

func Check(ctx context.Context) (Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	body, err := get(ctx, github, latestURL)
	if err != nil {
		return Release{}, err
	}
	defer body.Close()
	var data metadata
	if err := json.NewDecoder(io.LimitReader(body, 2<<20)).Decode(&data); err != nil {
		return Release{}, errors.New("invalid GitHub release metadata")
	}
	r, err := selectRelease(data, version.Display(), runtime.GOARCH)
	if err == nil && r.Available && r.Reason == "" {
		if _, err := installation(); err != nil {
			r.Reason = err.Error()
		} else {
			r.Installable = true
		}
	}
	return r, err
}

func selectRelease(data metadata, current, arch string) (Release, error) {
	if data.Draft || data.Prerelease {
		return Release{}, errors.New("release is not stable")
	}
	available, err := newer(data.Tag, current)
	if err != nil {
		return Release{}, err
	}
	r := Release{Current: current, Latest: data.Tag, Available: available, URL: releaseBase + "tag/" + data.Tag}
	if !available {
		return r, nil
	}
	name := "JozmozDNS-linux-" + arch
	for _, asset := range data.Assets {
		if asset.Name != name {
			continue
		}
		sum := strings.TrimPrefix(asset.Digest, "sha256:")
		_, err := hex.DecodeString(sum)
		if err != nil || !strings.HasPrefix(asset.Digest, "sha256:") || len(sum) != 64 || asset.Size <= 0 || asset.Size > maxBinary {
			r.Reason = "GitHub did not provide a valid SHA-256 digest and size"
			return r, nil
		}
		r.asset = releaseBase + "download/" + data.Tag + "/" + name
		r.size = asset.Size
		r.digest = strings.ToLower(sum)
		return r, nil
	}
	r.Reason = "No Linux binary is published for this CPU"
	return r, nil
}

// stage verifies both the byte count and GitHub's independently retrieved
// asset digest before making the staged executable runnable.
func stage(ctx context.Context, client *http.Client, r Release, dir string) (string, error) {
	body, err := get(ctx, client, r.asset)
	if err != nil {
		return "", err
	}
	defer body.Close()
	file, err := os.CreateTemp(dir, ".jozmozdns-download-*")
	if err != nil {
		return "", err
	}
	path := file.Name()
	ok := false
	defer func() {
		if !ok {
			file.Close()
			os.Remove(path)
		}
	}()
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, sum), io.LimitReader(body, r.size+1))
	if err != nil || n != r.size || hex.EncodeToString(sum.Sum(nil)) != r.digest {
		return "", errors.New("download rejected: size or SHA-256 mismatch")
	}
	if err = file.Chmod(0755); err != nil {
		return "", err
	}
	if err = file.Sync(); err != nil {
		return "", err
	}
	if err = file.Close(); err != nil {
		return "", err
	}
	ok = true
	return path, nil
}
