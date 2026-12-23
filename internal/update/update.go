package update

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	repoOwner    = "isac7722"
	repoName     = "git-extension"
	cacheTTL     = time.Hour
	cacheFile    = ".update_check"
	latestAPIURL = "https://api.github.com/repos/" + repoOwner + "/" + repoName + "/releases/latest"
)

type githubRelease struct {
	TagName string `json:"tag_name"`
}

// CheckLatest queries GitHub for the latest release version.
func CheckLatest() (string, error) {
	return checkLatest(&http.Client{Timeout: 5 * time.Second})
}

func checkLatest(client *http.Client) (string, error) {
	req, err := http.NewRequest("GET", latestAPIURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github.v3+json")

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub API returned %d", resp.StatusCode)
	}

	var release githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&release); err != nil {
		return "", err
	}
	return strings.TrimPrefix(release.TagName, "v"), nil
}

// IsNewer returns true if latest is a newer version than current.
func IsNewer(current, latest string) bool {
	if current == "dev" || current == "" {
		return false
	}
	c := parseVersion(current)
	l := parseVersion(latest)
	for i := 0; i < 3; i++ {
		if l[i] > c[i] {
			return true
		}
		if l[i] < c[i] {
			return false
		}
	}
	return false
}

func parseVersion(v string) [3]int {
	v = strings.TrimPrefix(v, "v")
	var parts [3]int
	if _, err := fmt.Sscanf(v, "%d.%d.%d", &parts[0], &parts[1], &parts[2]); err != nil {
		return parts
	}
	return parts
}

// IsHomebrew checks if ge was installed via Homebrew.
func IsHomebrew() bool {
	binPath, err := os.Executable()
	if err != nil {
		return false
	}
	binPath, err = filepath.EvalSymlinks(binPath)
	return err == nil && strings.Contains(binPath, "/Cellar/ge/")
}

// Upgrade performs the upgrade based on installation method.
func Upgrade(latest string) error {
	if IsHomebrew() {
		return upgradeHomebrew()
	}
	return upgradeBinary(latest)
}

func upgradeHomebrew() error {
	refresh := exec.Command("brew", "update")
	refresh.Stdout = os.Stdout
	refresh.Stderr = os.Stderr
	if err := refresh.Run(); err != nil {
		return err
	}
	cmd := exec.Command("brew", "upgrade", "isac7722/ge/ge")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func upgradeBinary(latest string) error {
	binPath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("cannot find ge binary: %w", err)
	}

	binPath, err = filepath.EvalSymlinks(binPath)
	if err != nil {
		return err
	}
	archiveName := fmt.Sprintf("%s_%s_%s_%s.tar.gz", repoName, latest, runtime.GOOS, runtime.GOARCH)
	downloadURL := fmt.Sprintf("https://github.com/%s/%s/releases/download/v%s/%s",
		repoOwner, repoName, latest, archiveName)

	resp, err := http.Get(downloadURL)
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
	}

	tmpDir, err := os.MkdirTemp(filepath.Dir(binPath), ".ge-upgrade-*")
	if errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("updating %s requires administrator permission; run sudo %q update: %w", binPath, binPath, err)
	}
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	if err := extractTarGz(resp.Body, tmpDir); err != nil {
		return fmt.Errorf("extract failed: %w", err)
	}

	newBin := filepath.Join(tmpDir, "ge")
	if _, err := os.Stat(newBin); err != nil {
		return fmt.Errorf("binary not found in archive")
	}

	// Stage on the installation filesystem so replacement is atomic.
	return os.Rename(newBin, binPath)
}

func extractTarGz(r io.Reader, dest string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		outPath := filepath.Join(dest, filepath.Base(hdr.Name))
		f, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY, os.FileMode(hdr.Mode))
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, tr); err != nil {
			_ = f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	return nil
}

// CachePath returns the path to the update check cache file.
func CachePath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".ge", cacheFile)
}

// CheckCached reads the cached update check result.
// Returns latest version and whether an update is available.
func CheckCached(current string) (latest string, hasUpdate bool) {
	latest, fresh := cached()
	return latest, fresh && IsNewer(current, latest)
}

func cached() (string, bool) {
	data, err := os.ReadFile(CachePath())
	if err != nil {
		return "", false
	}
	lines := strings.SplitN(string(data), "\n", 2)
	if len(lines) < 2 {
		return "", false
	}
	cachedVersion := strings.TrimSpace(lines[0])
	cachedTime, err := time.Parse(time.RFC3339, strings.TrimSpace(lines[1]))
	if err != nil {
		return "", false
	}
	ttl := cacheTTL
	if cachedVersion == "" {
		ttl = 5 * time.Minute
	}
	if time.Since(cachedTime) > ttl {
		return "", false
	}
	return cachedVersion, true
}

// Available checks at most once per cache period, including on short-lived commands.
func Available(current string) (string, bool) {
	return available(current, &http.Client{Timeout: time.Second})
}

func available(current string, client *http.Client) (string, bool) {
	latest, fresh := cached()
	if !fresh {
		var err error
		latest, err = checkLatest(client)
		if err != nil {
			latest = ""
		}
		writeCache(latest)
	}
	return latest, IsNewer(current, latest)
}

func writeCache(version string) {
	path := CachePath()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return
	}
	content := fmt.Sprintf("%s\n%s\n", version, time.Now().Format(time.RFC3339))
	f, err := os.CreateTemp(filepath.Dir(path), ".update-*")
	if err != nil {
		return
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.WriteString(content)
	if closeErr := f.Close(); err == nil && closeErr == nil {
		_ = os.Rename(f.Name(), path)
	}
}
