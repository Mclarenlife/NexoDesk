// Package updates validates signed NexoDesk releases and stages reversible updates.
package updates

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const ManifestURL = "https://raw.githubusercontent.com/Mclarenlife/NexoDesk/main/updates/preview.json"
const PublicKey = "cgkZrRMOHrfapIa48u/fiBh5dTdfMcSv/5mRX5KWaBE="
const MaxArchiveSize int64 = 1 << 30
const MaxExpandedSize int64 = 3 << 30
const MaxFiles = 50000

type Envelope struct {
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}
type Manifest struct {
	Schema       int     `json:"schema"`
	Version      string  `json:"version"`
	PublishedAt  string  `json:"published_at"`
	ReleaseNotes string  `json:"release_notes"`
	Assets       []Asset `json:"assets"`
}
type Asset struct {
	Platform string `json:"platform"`
	URL      string `json:"url"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	Root     string `json:"root"`
}

func strictJSON(data []byte, target any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(target) != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid update metadata")
	}
	return nil
}
func Verify(data []byte, key ed25519.PublicKey) (Manifest, error) {
	var e Envelope
	var m Manifest
	if len(data) > 128<<10 || strictJSON(data, &e) != nil {
		return m, errors.New("invalid update envelope")
	}
	p, err := base64.StdEncoding.Strict().DecodeString(e.Payload)
	if err != nil || len(p) > 64<<10 {
		return m, errors.New("invalid signed payload")
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(e.Signature)
	if err != nil || len(key) != ed25519.PublicKeySize || !ed25519.Verify(key, p, sig) {
		return m, errors.New("update signature verification failed")
	}
	if strictJSON(p, &m) != nil || m.Schema != 1 || !validVersion(m.Version) || len(m.ReleaseNotes) > 12000 || len(m.Assets) < 1 || len(m.Assets) > 2 {
		return Manifest{}, errors.New("unsupported release manifest")
	}
	if _, err = time.Parse(time.RFC3339, m.PublishedAt); err != nil {
		return Manifest{}, errors.New("invalid release timestamp")
	}
	seen := map[string]bool{}
	for _, a := range m.Assets {
		if a.Platform != "windows-x64" && a.Platform != "macos-arm64" || seen[a.Platform] || a.Size <= 0 || a.Size > MaxArchiveSize || a.Root != "NexoDesk-"+m.Version+"-"+a.Platform || !validAssetURL(a.URL) {
			return Manifest{}, errors.New("invalid release asset")
		}
		digest, err := hex.DecodeString(a.SHA256)
		if err != nil || len(digest) != 32 || a.SHA256 != strings.ToLower(a.SHA256) {
			return Manifest{}, errors.New("invalid package checksum")
		}
		seen[a.Platform] = true
	}
	return m, nil
}
func (m Manifest) Asset(platform string) (Asset, error) {
	for _, a := range m.Assets {
		if a.Platform == platform {
			return a, nil
		}
	}
	return Asset{}, errors.New("release has no package for this platform")
}
func publicKey() ed25519.PublicKey { key, _ := base64.StdEncoding.DecodeString(PublicKey); return key }

func validAssetURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host == "github.com" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && strings.HasPrefix(u.Path, "/Mclarenlife/NexoDesk/releases/download/") && strings.HasSuffix(u.Path, ".zip") && !strings.Contains(u.Path, "..") && u.RawPath == ""
}
func allowedDownloadURL(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" {
		return false
	}
	switch u.Host {
	case "github.com":
		return strings.HasPrefix(u.Path, "/Mclarenlife/NexoDesk/releases/download/")
	case "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com":
		return true
	}
	return false
}
func newClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || !allowedDownloadURL(req.URL) {
			return errors.New("release redirect is not allowed")
		}
		return nil
	}}
}
func get(ctx context.Context, client *http.Client, raw string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "NexoDesk-Updater")
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || response.ContentLength > max {
		return nil, errors.New("update server response rejected")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, max+1))
	if err != nil || int64(len(data)) > max {
		return nil, errors.New("update response exceeds limit")
	}
	return data, nil
}
func fetchManifest(ctx context.Context, client *http.Client, key ed25519.PublicKey) ([]byte, Manifest, error) {
	// The manifest must come from its fixed repository URL; redirects are refused.
	manifestClient := *client
	manifestClient.Timeout = 30 * time.Second
	manifestClient.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("manifest redirect refused") }
	data, err := get(ctx, &manifestClient, ManifestURL, 128<<10)
	if err != nil {
		return nil, Manifest{}, err
	}
	m, err := Verify(data, key)
	return data, m, err
}

var versionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*))?$`)

func numeric(v string) bool {
	if v == "" {
		return false
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
func validVersion(v string) bool {
	if len(v) > 80 || !versionPattern.MatchString(v) {
		return false
	}
	match := versionPattern.FindStringSubmatch(v)
	for _, part := range strings.Split(match[4], ".") {
		if numeric(part) && len(part) > 1 && part[0] == '0' {
			return false
		}
	}
	return true
}

// CompareVersions follows SemVer core and prerelease ordering; build metadata is
// intentionally excluded from this updater's accepted release version format.
func CompareVersions(a, b string) (int, error) {
	if !validVersion(a) || !validVersion(b) {
		return 0, errors.New("invalid application version")
	}
	ma, mb := versionPattern.FindStringSubmatch(a), versionPattern.FindStringSubmatch(b)
	compare := func(x, y string) int {
		if len(x) < len(y) {
			return -1
		}
		if len(x) > len(y) {
			return 1
		}
		return strings.Compare(x, y)
	}
	for i := 1; i <= 3; i++ {
		if c := compare(ma[i], mb[i]); c != 0 {
			return c, nil
		}
	}
	if ma[4] == mb[4] {
		return 0, nil
	}
	if ma[4] == "" {
		return 1, nil
	}
	if mb[4] == "" {
		return -1, nil
	}
	pa, pb := strings.Split(ma[4], "."), strings.Split(mb[4], ".")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		x, y := pa[i], pb[i]
		nx, ny := numeric(x), numeric(y)
		var c int
		if nx && ny {
			c = compare(x, y)
		} else if nx {
			c = -1
		} else if ny {
			c = 1
		} else {
			c = strings.Compare(x, y)
		}
		if c != 0 {
			return c, nil
		}
	}
	if len(pa) < len(pb) {
		return -1, nil
	}
	return 1, nil
}
