package updater

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStableVersionOrdering(t *testing.T) {
	for _, c := range []struct {
		latest, local string
		want          bool
	}{
		{"v2.10.0", "v2.9.9", true}, {"v3.0.0", "v2.10.0", true}, {"v2.8.1", "v2.8.2", false}, {"v2.8.2", "v2.8.2", false}, {"v2.8.2", "v2.8.2-rc.1", true},
	} {
		if got, err := newer(c.latest, c.local); err != nil || got != c.want {
			t.Errorf("%s vs %s: %t %v", c.latest, c.local, got, err)
		}
	}
	for _, tag := range []string{"v2.08.1", "2.8.2", "v3.0.0-rc.1", "v3.0.0/../../x", "v2.8", "v2.8.1\n", "v2.8.+1"} {
		if _, err := parseTag(tag); err == nil {
			t.Errorf("accepted %q", tag)
		}
	}
}

func TestSelectRelease(t *testing.T) {
	var m metadata
	if err := json.Unmarshal([]byte(`{"tag_name":"v2.8.2","assets":[{"name":"JozmozDNS-linux-amd64","size":3,"digest":"sha256:`+strings.Repeat("a", 64)+`"}]}`), &m); err != nil {
		t.Fatal(err)
	}
	r, err := selectRelease(m, "v2.8.1", "amd64")
	if err != nil || !r.Available || r.asset != releaseBase+"download/v2.8.2/JozmozDNS-linux-amd64" || r.size != 3 || r.digest != strings.Repeat("a", 64) {
		t.Fatalf("%+v %v", r, err)
	}
	if r, _ := selectRelease(m, "v2.8.1", "arm64"); r.asset != "" || r.Reason == "" {
		t.Fatal("missing architecture")
	}
	m.Assets[0].Digest = ""
	if r, _ := selectRelease(m, "v2.8.1", "amd64"); r.asset != "" || r.Reason == "" {
		t.Fatal("missing digest")
	}
	m.Prerelease = true
	if _, err := selectRelease(m, "v2.8.1", "amd64"); err == nil {
		t.Fatal("accepted prerelease")
	}
}

func TestVerifiedDownload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "abc") }))
	defer srv.Close()
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("abc")))
	for _, c := range []struct {
		size int64
		hash string
		ok   bool
	}{{3, sum, true}, {2, sum, false}, {4, sum, false}, {3, strings.Repeat("b", 64), false}} {
		dir := t.TempDir()
		path, err := stage(context.Background(), srv.Client(), Release{asset: srv.URL, size: c.size, digest: c.hash}, dir)
		if (err == nil) != c.ok {
			t.Fatalf("%+v: %v", c, err)
		}
		if c.ok {
			data, err := os.ReadFile(path)
			if err != nil || string(data) != "abc" {
				t.Fatal(err)
			}
		} else if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Fatal("rejected download left a file")
		}
	}
}

func TestReplaceAndHealthRollback(t *testing.T) {
	for _, fail := range []bool{true, false} {
		dir := t.TempDir()
		path, staged := filepath.Join(dir, "daemon"), filepath.Join(dir, "stage")
		for file, data := range map[string]string{path: "old", staged: "new", path + ".previous": "ancient"} {
			if err := os.WriteFile(file, []byte(data), 0755); err != nil {
				t.Fatal(err)
			}
		}
		contents := func(name string) string {
			data, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			return string(data)
		}
		calls := 0
		err := replace(path, staged, func(p string) error {
			calls++
			if calls == 1 && contents(p) != "new" {
				t.Fatal("wrong staged file")
			}
			if fail && calls == 1 {
				return errors.New("unhealthy")
			}
			return nil
		})
		if fail {
			if err == nil || calls != 2 || contents(path) != "old" {
				t.Fatalf("rollback failed: %v, calls=%d", err, calls)
			}
		} else if err != nil || calls != 1 || contents(path) != "new" || contents(path+".previous") != "old" {
			t.Fatalf("replacement failed: %v", err)
		}
	}
}

func TestRejectUnexpectedRedirect(t *testing.T) {
	for _, url := range []string{"http://github.com/x", "https://github.com.bad.example/", "https://foo@github.com/", "https://127.0.0.1/"} {
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			t.Fatal(err)
		}
		if github.CheckRedirect(req, nil) == nil {
			t.Errorf("accepted redirect to %s", url)
		}
	}
}
