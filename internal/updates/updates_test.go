package updates

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func signed(t *testing.T, manifest Manifest, key ed25519.PrivateKey) []byte {
	t.Helper()
	payload, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(Envelope{base64.StdEncoding.EncodeToString(payload), base64.StdEncoding.EncodeToString(ed25519.Sign(key, payload))})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

type zipEntry struct {
	name, body string
	mode       os.FileMode
}

func makeZip(t *testing.T, entries []zipEntry) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		h.SetMode(e.mode)
		out, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = out.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func fixture(t *testing.T) (*Manager, Manifest) {
	t.Helper()
	dir := t.TempDir()
	target := filepath.Join(dir, "NexoDesk")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	oldBuild, _ := json.Marshal(Build{"NexoDesk", "0.3.0-preview", "windows-x64"})
	for name, value := range map[string]string{"BUILD.json": string(oldBuild), "NexoDesk.exe": "MZ original app", "nexodesk-helper.exe": "MZ original helper", "nexodesk-updater.exe": "MZ original updater"} {
		if err := os.WriteFile(filepath.Join(target, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	version := "0.4.0-preview"
	root := "NexoDesk-" + version + "-windows-x64"
	build, _ := json.Marshal(Build{"NexoDesk", version, "windows-x64"})
	archive := makeZip(t, []zipEntry{{root + "/BUILD.json", string(build), 0644}, {root + "/NexoDesk.exe", "MZ new app", 0755}, {root + "/nexodesk-helper.exe", "MZ new helper", 0755}, {root + "/nexodesk-updater.exe", "MZ new updater", 0755}})
	hash := sha256.Sum256(archive)
	asset := Asset{"windows-x64", "https://github.com/Mclarenlife/NexoDesk/releases/download/v" + version + "/" + root + ".zip", hex.EncodeToString(hash[:]), int64(len(archive)), root}
	manifest := Manifest{1, version, "2026-12-03T00:00:00Z", "Fixture release", []Asset{asset}}
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	envelope := signed(t, manifest, private)
	client := newClient()
	client.Transport = transportFunc(func(r *http.Request) (*http.Response, error) {
		var body []byte
		switch r.URL.String() {
		case ManifestURL:
			body = envelope
		case asset.URL:
			body = archive
		default:
			return nil, errors.New("test attempted an unexpected network request")
		}
		return &http.Response{StatusCode: 200, ContentLength: int64(len(body)), Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header), Request: r}, nil
	})
	m := &Manager{Target: target, Platform: "windows-x64", StateDir: filepath.Join(dir, "state"), Client: client, rename: os.Rename, key: pub}
	return m, manifest
}
func stage(t *testing.T, m *Manager, version string) {
	t.Helper()
	if _, err := m.Stage(context.Background(), version); err != nil {
		t.Fatal(err)
	}
}
func assertVersion(t *testing.T, m *Manager, version string) {
	t.Helper()
	b, err := m.build()
	if err != nil || b.Version != version {
		t.Fatalf("expected intact %s, got %+v %v", version, b, err)
	}
}

func TestSignedManifestAndStrictSemver(t *testing.T) {
	_, m := fixture(t)
	pub, key, _ := ed25519.GenerateKey(rand.Reader)
	data := signed(t, m, key)
	if _, err := Verify(data, pub); err != nil {
		t.Fatal(err)
	}
	var envelope Envelope
	_ = json.Unmarshal(data, &envelope)
	raw, _ := base64.StdEncoding.DecodeString(envelope.Payload)
	raw = bytes.Replace(raw, []byte("0.4.0-preview"), []byte("9.4.0-preview"), 1)
	envelope.Payload = base64.StdEncoding.EncodeToString(raw)
	tampered, _ := json.Marshal(envelope)
	if _, err := Verify(tampered, pub); err == nil {
		t.Fatal("tampered signed payload accepted")
	}
	wrong, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := Verify(data, wrong); err == nil {
		t.Fatal("wrong signing key accepted")
	}
	ordered := []string{"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0"}
	for i := 1; i < len(ordered); i++ {
		if c, err := CompareVersions(ordered[i], ordered[i-1]); err != nil || c <= 0 {
			t.Fatal("SemVer order wrong", ordered[i], err)
		}
	}
	if c, err := CompareVersions("1.0.0-999999999999999999999999", "1.0.0-1000000000000000000000000"); err != nil || c >= 0 {
		t.Fatal("large numeric prerelease ordered lexically")
	}
	for _, v := range []string{"01.0.0", "1.0.0-01", "1.0.0-alpha.00", "1.0.0+build", "../1.0.0"} {
		if validVersion(v) {
			t.Fatal("invalid version accepted", v)
		}
	}
}
func TestDownloadHostPolicy(t *testing.T) {
	for _, raw := range []string{"http://github.com/Mclarenlife/NexoDesk/releases/download/v1/a.zip", "https://github.com.evil.test/a.zip", "https://github.com/other/repo/releases/download/v1/a.zip", "https://user@github.com/Mclarenlife/NexoDesk/releases/download/v1/a.zip", "https://github.com:443/Mclarenlife/NexoDesk/releases/download/v1/a.zip"} {
		u, _ := url.Parse(raw)
		if allowedDownloadURL(u) {
			t.Fatal("untrusted redirect accepted", raw)
		}
	}
	for _, host := range []string{"release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com"} {
		u, _ := url.Parse("https://" + host + "/release.zip?temporary=signature")
		if !allowedDownloadURL(u) {
			t.Fatal("release host rejected")
		}
	}
	client := newClient()
	u, _ := url.Parse("https://evil.test/file")
	if client.CheckRedirect(&http.Request{URL: u}, nil) == nil {
		t.Fatal("redirect client bypassed host policy")
	}
}
func TestArchiveRejectsTraversalLinksAndPathCollisions(t *testing.T) {
	root := "NexoDesk-0.4.0-preview-windows-x64"
	asset := Asset{Root: root, Platform: "windows-x64"}
	bad := [][]zipEntry{{{"../escaped", "x", 0644}}, {{root + "/../escaped", "x", 0644}}, {{root + "/CON.txt", "x", 0644}}, {{root + "/file:stream", "x", 0644}}, {{root + "/file", "x", 0644}, {root + "/FILE", "x", 0644}}, {{root + "/link", "../../outside", os.ModeSymlink | 0777}}, {{root + "\\file", "x", 0644}}, {{root + "/file.", "x", 0644}}}
	for _, entries := range bad {
		dir := t.TempDir()
		archive := filepath.Join(dir, "package.zip")
		if err := os.WriteFile(archive, makeZip(t, entries), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Extract(archive, filepath.Join(dir, "unpacked"), asset); err == nil {
			t.Fatal("unsafe archive accepted", entries)
		}
	}
	mac := Asset{Root: "NexoDesk-0.4.0-preview-macos-arm64", Platform: "macos-arm64"}
	for _, link := range []string{"/etc/passwd", "../../../../outside", "../loop"} {
		dir := t.TempDir()
		archive := filepath.Join(dir, "package.zip")
		entries := []zipEntry{{mac.Root + "/NexoDesk.app/Frameworks/loop", link, os.ModeSymlink | 0777}}
		_ = os.WriteFile(archive, makeZip(t, entries), 0600)
		if _, err := Extract(archive, filepath.Join(dir, "out"), mac); err == nil {
			t.Fatal("external or cyclic Mac link accepted")
		}
	}
}
func TestStageInstallAndExplicitRollback(t *testing.T) {
	m, manifest := fixture(t)
	check, err := m.Check(context.Background())
	if err != nil || !check.Available || check.Version != manifest.Version {
		t.Fatal(check, err)
	}
	stage(t, m, manifest.Version)
	assertVersion(t, m, "0.3.0-preview")
	if err = m.Prepare("install"); err != nil {
		t.Fatal(err)
	}
	if err = m.Apply(); err != nil {
		t.Fatal(err)
	}
	assertVersion(t, m, manifest.Version)
	status, err := m.Status()
	if err != nil || !status.CanRollback || status.BackupVersion != "0.3.0-preview" {
		t.Fatal(status, err)
	}
	if err = m.Prepare("rollback"); err != nil {
		t.Fatal(err)
	}
	if err = m.Apply(); err != nil {
		t.Fatal(err)
	}
	assertVersion(t, m, "0.3.0-preview")
}
func TestTamperedStageAndReceiptCannotBypassSignature(t *testing.T) {
	for _, afterPrepare := range []bool{false, true} {
		m, manifest := fixture(t)
		stage(t, m, manifest.Version)
		if afterPrepare {
			if err := m.Prepare("install"); err != nil {
				t.Fatal(err)
			}
		}
		s, _ := m.load()
		if err := os.WriteFile(filepath.Join(s.StageApp, "NexoDesk.exe"), []byte("MZ attacker modified executable"), 0600); err != nil {
			t.Fatal(err)
		}
		s.StageInventory, _ = Snapshot(s.StageApp)
		if err := m.save(&s); err != nil {
			t.Fatal(err)
		}
		var err error
		if afterPrepare {
			err = m.Apply()
		} else {
			err = m.Prepare("install")
		}
		if err == nil {
			t.Fatal("stage plus receipt modification bypassed the signed ZIP")
		}
		assertVersion(t, m, "0.3.0-preview")
	}
}
func TestTamperedArchiveAndBackupRejected(t *testing.T) {
	m, manifest := fixture(t)
	stage(t, m, manifest.Version)
	s, _ := m.load()
	if err := os.WriteFile(filepath.Join(s.StageDir, "package.zip"), []byte("different archive"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.Prepare("install"); err == nil {
		t.Fatal("modified archive accepted")
	}
	m, manifest = fixture(t)
	stage(t, m, manifest.Version)
	if err := m.Prepare("install"); err != nil {
		t.Fatal(err)
	}
	if err := m.Apply(); err != nil {
		t.Fatal(err)
	}
	s, _ = m.load()
	_ = os.WriteFile(filepath.Join(s.Backup, "NexoDesk.exe"), []byte("damaged backup"), 0600)
	if err := m.Prepare("rollback"); err == nil {
		t.Fatal("damaged backup accepted")
	}
	assertVersion(t, m, manifest.Version)
}
func TestReplacementAndJournalFailuresRestoreOriginal(t *testing.T) {
	for _, failure := range []string{"second-rename", "commit-state"} {
		t.Run(failure, func(t *testing.T) {
			m, manifest := fixture(t)
			stage(t, m, manifest.Version)
			if err := m.Prepare("install"); err != nil {
				t.Fatal(err)
			}
			if failure == "second-rename" {
				calls := 0
				m.rename = func(a, b string) error {
					calls++
					if calls == 2 {
						return errors.New("simulated locked destination")
					}
					return os.Rename(a, b)
				}
			} else {
				m.saveHook = func(s State) error {
					if s.Status == "installed" {
						return errors.New("simulated journal disk failure")
					}
					return nil
				}
			}
			if err := m.Apply(); err == nil {
				t.Fatal("failure did not propagate")
			}
			assertVersion(t, m, "0.3.0-preview")
			s, err := m.load()
			if err != nil || s.Status != "failed" || s.RecoveryBackup != "" {
				t.Fatal("failure left an unexplained replacement state", err)
			}
		})
	}
}
func simulateCrash(t *testing.T, call func()) {
	t.Helper()
	panicked := false
	func() {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		call()
	}()
	if !panicked {
		t.Fatal("fixture crash did not happen")
	}
}
func TestInterruptedMovesRetainRecoverableJournal(t *testing.T) {
	for _, phase := range []string{"between-renames", "after-renames"} {
		t.Run(phase, func(t *testing.T) {
			m, manifest := fixture(t)
			stage(t, m, manifest.Version)
			if err := m.Prepare("install"); err != nil {
				t.Fatal(err)
			}
			if phase == "between-renames" {
				calls := 0
				m.rename = func(a, b string) error {
					calls++
					if calls == 2 {
						panic("simulated process exit")
					}
					return os.Rename(a, b)
				}
			} else {
				m.saveHook = func(s State) error {
					if s.Status == "installed" {
						panic("simulated process exit")
					}
					return nil
				}
			}
			simulateCrash(t, func() { _ = m.Apply() })
			m.rename = os.Rename
			m.saveHook = nil
			status, err := m.Status()
			if err != nil || status.Status != "recovery_required" || status.RecoveryPath == "" {
				t.Fatal("interrupted replacement lost its backup location", status, err)
			}
			if err = m.Prepare("recover"); err != nil {
				t.Fatal(err)
			}
			if err = m.Apply(); err != nil {
				t.Fatal(err)
			}
			assertVersion(t, m, "0.3.0-preview")
		})
	}
}
func TestWaitingTimeoutDoesNotKillOrReplaceApplication(t *testing.T) {
	m, manifest := fixture(t)
	stage(t, m, manifest.Version)
	if err := m.Prepare("install"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := m.WaitAndApply(ctx, os.Getpid()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("waiting did not time out", err)
	}
	assertVersion(t, m, "0.3.0-preview")
	s, err := m.Status()
	if err != nil || s.Status != "failed" || !strings.Contains(s.Error, "超时") {
		t.Fatal("timeout was not visible", s, err)
	}
}

func TestCancellationAndMacBackupRemainRecoverable(t *testing.T) {
	m, manifest := fixture(t)
	stage(t, m, manifest.Version)
	if err := m.Prepare("install"); err != nil {
		t.Fatal(err)
	}
	if err := m.CancelWaiting(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := m.WaitAndApply(ctx, os.Getpid()); err == nil {
		t.Fatal("cancelled operation continued")
	}
	assertVersion(t, m, "0.3.0-preview")
	target := filepath.Join(t.TempDir(), "NexoDesk.app")
	backup := backupPath(target, "macos-arm64")
	if !strings.HasSuffix(backup, ".app") || !validBackup(target, "macos-arm64", backup) {
		t.Fatal("Mac backup cannot be opened as an application")
	}
	if validBackup(target, "macos-arm64", backup+".changed") {
		t.Fatal("noncanonical backup suffix accepted")
	}
}

func TestExpiredWaitAndStaleWorkerCannotApplyNextOperation(t *testing.T) {
	m, manifest := fixture(t)
	stage(t, m, manifest.Version)
	if err := m.Prepare("install"); err != nil {
		t.Fatal(err)
	}
	oldID := m.PreparedOperationID()
	if err := m.CancelWaiting(); err != nil {
		t.Fatal(err)
	}
	if err := m.Prepare("install"); err != nil {
		t.Fatal(err)
	}
	newID := m.PreparedOperationID()
	if oldID == newID {
		t.Fatal("operation identity was reused")
	}
	if err := m.Apply(oldID); err == nil {
		t.Fatal("cancelled worker applied newer operation")
	}
	if err := m.FailWaiting(oldID, "stale timeout"); err == nil {
		t.Fatal("cancelled worker changed newer operation")
	}
	if err := m.WaitAndApply(context.Background(), os.Getpid(), oldID); err == nil {
		t.Fatal("stale worker kept waiting")
	}
	s, err := m.load()
	if err != nil || s.Status != "waiting" || s.OperationID != newID {
		t.Fatal("new operation was changed by stale worker")
	}
	s.WaitUntil = time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
	if err = m.save(&s); err != nil {
		t.Fatal(err)
	}
	status, err := m.Status()
	if err != nil || status.Status != "failed" || !strings.Contains(status.Error, "超时") {
		t.Fatal("orphaned wait did not expire", status, err)
	}
	if err = m.Prepare("install"); err != nil {
		t.Fatal("expired wait still blocks retry", err)
	}
	assertVersion(t, m, "0.3.0-preview")
}
