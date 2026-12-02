package updates

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type Build struct {
	Product  string `json:"product"`
	Version  string `json:"version"`
	Platform string `json:"platform"`
}
type Manager struct {
	Target, Platform, StateDir string
	Client                     *http.Client
	rename                     func(string, string) error
	key                        ed25519.PublicKey
	saveHook                   func(State) error
	preparedOperation          string
}
type State struct {
	Schema            int             `json:"schema"`
	Target            string          `json:"target"`
	Platform          string          `json:"platform"`
	Status            string          `json:"status"`
	Error             string          `json:"error,omitempty"`
	StageDir          string          `json:"stage_dir,omitempty"`
	StageApp          string          `json:"stage_app,omitempty"`
	Envelope          json.RawMessage `json:"envelope,omitempty"`
	StageVersion      string          `json:"stage_version,omitempty"`
	StageInventory    Inventory       `json:"stage_inventory,omitempty"`
	Backup            string          `json:"backup,omitempty"`
	BackupVersion     string          `json:"backup_version,omitempty"`
	BackupInventory   Inventory       `json:"backup_inventory,omitempty"`
	WaitingAction     string          `json:"waiting_action,omitempty"`
	UpdatedAt         string          `json:"updated_at"`
	RecoveryBackup    string          `json:"recovery_backup,omitempty"`
	RecoverySource    string          `json:"recovery_source,omitempty"`
	RecoveryVersion   string          `json:"recovery_version,omitempty"`
	RecoveryInventory Inventory       `json:"recovery_inventory,omitempty"`
	OperationID       string          `json:"operation_id,omitempty"`
	WaitUntil         string          `json:"wait_until,omitempty"`
}
type Status struct {
	CurrentVersion string `json:"current_version"`
	Platform       string `json:"platform"`
	Status         string `json:"status"`
	Error          string `json:"error,omitempty"`
	StagedVersion  string `json:"staged_version,omitempty"`
	BackupVersion  string `json:"backup_version,omitempty"`
	CanRollback    bool   `json:"can_rollback"`
	RecoveryPath   string `json:"recovery_path,omitempty"`
}
type CheckResult struct {
	CurrentVersion string `json:"current_version"`
	Version        string `json:"version"`
	Available      bool   `json:"available"`
	ReleaseNotes   string `json:"release_notes"`
	Size           int64  `json:"size"`
	PublishedAt    string `json:"published_at"`
}

func stateDirectory(target string) (string, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	canonical := filepath.Clean(target)
	if runtime.GOOS == "windows" {
		canonical = strings.ToLower(canonical)
	}
	hash := sha256.Sum256([]byte(canonical))
	return filepath.Join(cache, "NexoDesk", "updates", hex.EncodeToString(hash[:16])), nil
}
func backupPrefix(target, platform string) string {
	name := filepath.Base(target)
	if platform == "macos-arm64" {
		name = strings.TrimSuffix(name, ".app")
	}
	return name + ".nexodesk-backup-"
}
func backupPath(target, platform string) string {
	name := backupPrefix(target, platform) + token()
	if platform == "macos-arm64" {
		name += ".app"
	}
	return filepath.Join(filepath.Dir(target), name)
}
func validBackup(target, platform, backup string) bool {
	if filepath.Dir(backup) != filepath.Dir(target) || !strings.HasPrefix(filepath.Base(backup), backupPrefix(target, platform)) {
		return false
	}
	suffix := strings.TrimPrefix(filepath.Base(backup), backupPrefix(target, platform))
	if platform == "macos-arm64" {
		if !strings.HasSuffix(suffix, ".app") {
			return false
		}
		suffix = strings.TrimSuffix(suffix, ".app")
	}
	bytes, err := hex.DecodeString(suffix)
	return err == nil && len(bytes) == 12
}
func Open(executable string) (*Manager, error) {
	platform := ""
	target := ""
	if runtime.GOOS == "windows" && runtime.GOARCH == "amd64" {
		platform = "windows-x64"
		target = filepath.Dir(executable)
	}
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		platform = "macos-arm64"
		target = filepath.Dir(filepath.Dir(filepath.Dir(executable)))
	}
	if platform == "" {
		return nil, errors.New("unsupported update platform")
	}
	dir, err := stateDirectory(target)
	if err != nil {
		return nil, err
	}
	m := &Manager{Target: target, Platform: platform, StateDir: dir, Client: newClient(), rename: os.Rename}
	// If a crash interrupted the folder switch, opening the retained backup
	// exposes the original installation's recovery journal in its update page.
	if index := strings.LastIndex(target, ".nexodesk-backup-"); index > 0 {
		original := target[:index]
		if platform == "macos-arm64" {
			original += ".app"
		}
		originalDir, e := stateDirectory(original)
		if e == nil {
			candidate := &Manager{Target: original, Platform: platform, StateDir: originalDir, Client: newClient(), rename: os.Rename}
			if state, e := candidate.load(); e == nil && state.RecoveryBackup == target && validBackup(original, platform, target) {
				m = candidate
			}
		}
	}
	_, err = m.build()
	if err != nil {
		if state, e := m.load(); e == nil && state.RecoveryBackup != "" {
			return m, nil
		}
	}
	return m, err
}
func readBuild(target, platform string) (Build, error) {
	file := filepath.Join(target, "BUILD.json")
	if platform == "macos-arm64" {
		file = filepath.Join(target, "Contents", "Resources", "NEXODESK-BUILD.json")
	}
	data, err := safeRead(file, 65536)
	var b Build
	if err != nil {
		return b, err
	}
	if json.Unmarshal(data, &b) != nil || b.Product != "NexoDesk" || b.Platform != platform || !validVersion(b.Version) {
		return b, errors.New("unrecognized NexoDesk installation")
	}
	return b, nil
}
func (m *Manager) build() (Build, error) {
	if !filepath.IsAbs(m.Target) || filepath.Clean(m.Target) != m.Target {
		return Build{}, errors.New("installation path is invalid")
	}
	if info, err := os.Lstat(m.Target); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return Build{}, errors.New("installation must be a real directory")
	}
	return readBuild(m.Target, m.Platform)
}
func safeRead(path string, max int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > max {
		return nil, errors.New("invalid update state file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil || int64(len(data)) > max {
		return nil, errors.New("update state exceeds limit")
	}
	return data, nil
}
func (m *Manager) statePath() string { return filepath.Join(m.StateDir, "state.json") }
func (m *Manager) load() (State, error) {
	s := State{Schema: 1, Target: m.Target, Platform: m.Platform, Status: "idle"}
	data, err := safeRead(m.statePath(), 16<<20)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if strictJSON(data, &s) != nil || s.Schema != 1 || s.Target != m.Target || s.Platform != m.Platform {
		return State{}, errors.New("update state belongs to another installation")
	}
	if s.StageDir != "" && (filepath.Dir(s.StageDir) != filepath.Dir(m.Target) || !strings.HasPrefix(filepath.Base(s.StageDir), ".nexodesk-stage-")) {
		return State{}, errors.New("invalid staging location")
	}
	if s.StageApp != "" && (s.StageDir == "" || !within(filepath.Join(s.StageDir, "unpacked"), s.StageApp)) {
		return State{}, errors.New("invalid staged application location")
	}
	if s.Backup != "" && !validBackup(m.Target, m.Platform, s.Backup) {
		return State{}, errors.New("invalid rollback location")
	}
	if s.RecoveryBackup != "" && (!validBackup(m.Target, m.Platform, s.RecoveryBackup) || (s.RecoverySource != s.StageApp && s.RecoverySource != s.Backup)) {
		return State{}, errors.New("invalid recovery journal")
	}
	return s, nil
}
func (m *Manager) save(s *State) error {
	if m.saveHook != nil {
		if err := m.saveHook(*s); err != nil {
			return err
		}
	}
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(m.StateDir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(m.StateDir, ".state-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return replaceState(tmp, m.statePath())
}
func (m *Manager) lock() (*os.File, error) {
	if err := os.MkdirAll(m.StateDir, 0700); err != nil {
		return nil, err
	}
	return acquireLock(filepath.Join(m.StateDir, "update.lock"))
}
func (m *Manager) Status() (Status, error) {
	s, err := m.load()
	if err != nil {
		return Status{}, err
	}
	if s.Status == "waiting" {
		if deadline, e := time.Parse(time.RFC3339, s.WaitUntil); e != nil || !deadline.After(time.Now()) {
			_ = m.FailWaiting(s.OperationID, "等待退出已超时，本次操作已取消；请重新安排安装。")
			s, err = m.load()
			if err != nil {
				return Status{}, err
			}
		}
	}
	b, err := m.build()
	if err != nil {
		if s.RecoveryBackup == "" {
			return Status{}, err
		}
		b.Version = s.RecoveryVersion
	}
	status := s.Status
	if s.RecoveryBackup != "" && status != "waiting" {
		status = "recovery_required"
	}
	stageVersion := s.StageVersion
	if s.StageApp == "" || len(s.StageInventory) == 0 {
		stageVersion = ""
	}
	return Status{b.Version, m.Platform, status, s.Error, stageVersion, s.BackupVersion, s.Backup != "", s.RecoveryBackup}, nil
}
func (m *Manager) Check(ctx context.Context) (CheckResult, error) {
	b, err := m.build()
	if err != nil {
		return CheckResult{}, err
	}
	_, manifest, err := fetchManifest(ctx, m.Client, m.trustedKey())
	if err != nil {
		return CheckResult{}, err
	}
	asset, err := manifest.Asset(m.Platform)
	if err != nil {
		return CheckResult{}, err
	}
	order, err := CompareVersions(manifest.Version, b.Version)
	if err != nil {
		return CheckResult{}, err
	}
	return CheckResult{b.Version, manifest.Version, order > 0, manifest.ReleaseNotes, asset.Size, manifest.PublishedAt}, nil
}
func token() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func (m *Manager) Stage(ctx context.Context, version string) (Status, error) {
	lock, err := m.lock()
	if err != nil {
		return Status{}, err
	}
	defer lock.Close()
	s, err := m.load()
	if err != nil {
		return Status{}, err
	}
	if s.Status == "waiting" || s.RecoveryBackup != "" {
		return Status{}, errors.New("an installation is already waiting for application exit")
	}
	b, err := m.build()
	if err != nil {
		return Status{}, err
	}
	data, manifest, err := fetchManifest(ctx, m.Client, m.trustedKey())
	if err != nil {
		return Status{}, err
	}
	order, err := CompareVersions(manifest.Version, b.Version)
	if err != nil || order <= 0 || manifest.Version != version {
		return Status{}, errors.New("selected update is no longer a newer release")
	}
	asset, err := manifest.Asset(m.Platform)
	if err != nil {
		return Status{}, err
	}
	stage := filepath.Join(filepath.Dir(m.Target), ".nexodesk-stage-"+token())
	if err = os.Mkdir(stage, 0700); err != nil {
		return Status{}, err
	}
	// Old staging directories are retained until a later explicit cleanup; never
	// remove a directory merely because a mutable state file names it.
	s.StageDir = stage
	s.StageApp = ""
	s.StageInventory = nil
	s.StageVersion = version
	s.Envelope = data
	s.Status = "downloading"
	s.Error = ""
	if err = m.save(&s); err != nil {
		return Status{}, err
	}
	fail := func(e error) (Status, error) {
		s.Status = "failed"
		s.Error = "下载或验证失败，当前版本保持不变。"
		_ = m.save(&s)
		return Status{}, e
	}
	archive := filepath.Join(stage, "package.zip")
	if err = m.download(ctx, asset, archive); err != nil {
		return fail(err)
	}
	s.Status = "verifying"
	if err = m.save(&s); err != nil {
		return fail(err)
	}
	app, err := Extract(archive, filepath.Join(stage, "unpacked"), asset)
	if err != nil {
		return fail(err)
	}
	if err = validatePackage(app, m.Platform, version); err != nil {
		return fail(err)
	}
	files, err := Snapshot(app)
	if err != nil {
		return fail(err)
	}
	s.StageApp = app
	s.StageInventory = files
	s.Status = "staged"
	if err = m.save(&s); err != nil {
		return fail(err)
	}
	return m.Status()
}
func (m *Manager) download(ctx context.Context, a Asset, path string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "NexoDesk-Updater")
	response, err := m.Client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 || response.ContentLength > a.Size {
		return errors.New("release download was rejected")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(response.Body, a.Size+1))
	syncErr := f.Sync()
	closeErr := f.Close()
	if copyErr != nil || syncErr != nil || closeErr != nil || n != a.Size || hex.EncodeToString(h.Sum(nil)) != a.SHA256 {
		return errors.New("release size or checksum mismatch")
	}
	return nil
}
func validatePackage(app, platform, version string) error {
	b, err := readBuild(app, platform)
	if err != nil || b.Version != version {
		return errors.New("package build identity does not match signed release")
	}
	names := []string{"NexoDesk.exe", "nexodesk-helper.exe", "nexodesk-updater.exe"}
	if platform == "macos-arm64" {
		names = []string{"Contents/MacOS/NexoDesk", "Contents/MacOS/nexodesk-helper", "Contents/MacOS/nexodesk-updater", "Contents/MacOS/nexodesk-keychain"}
	}
	for _, name := range names {
		info, err := os.Lstat(filepath.Join(app, filepath.FromSlash(name)))
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || platform == "macos-arm64" && info.Mode().Perm()&0111 == 0 {
			return errors.New("release is missing a required desktop component")
		}
	}
	return verifyNativeBundle(app, platform)
}

func (m *Manager) trustedKey() ed25519.PublicKey {
	if m.key != nil {
		return m.key
	}
	return publicKey()
}
func (m *Manager) verifyStage(s State) error {
	manifest, err := Verify(s.Envelope, m.trustedKey())
	if err != nil || manifest.Version != s.StageVersion {
		return errors.New("staged release signature is invalid")
	}
	a, err := manifest.Asset(m.Platform)
	if err != nil {
		return err
	}
	expected := filepath.Join(s.StageDir, "unpacked", filepath.FromSlash(appRelative(a)))
	if s.StageApp != expected || len(s.StageInventory) == 0 {
		return errors.New("staged release location is invalid")
	}
	// The mutable receipt is not a source of executable authenticity. Rebuild
	// the expected inventory from ZIP bytes authenticated by the signed hash.
	if info, e := os.Lstat(s.StageDir); e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("invalid staging directory")
	}
	stageReal, e := filepath.EvalSymlinks(s.StageDir)
	if e != nil {
		return e
	}
	appReal, e := filepath.EvalSymlinks(s.StageApp)
	if e != nil || !within(stageReal, appReal) {
		return errors.New("staged application path escapes its private directory")
	}
	archive := filepath.Join(s.StageDir, "package.zip")
	if info, e := os.Lstat(archive); e != nil || !info.Mode().IsRegular() {
		return errors.New("staged archive is not a regular file")
	}
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, a.Size+1))
	_ = f.Close()
	if err != nil || n != a.Size || hex.EncodeToString(h.Sum(nil)) != a.SHA256 {
		return errors.New("staged archive is no longer authentic")
	}
	verified := filepath.Join(s.StageDir, "verify-"+token())
	// This path is generated in this call, never read from the mutable receipt.
	defer func() {
		if filepath.Dir(verified) == s.StageDir && strings.HasPrefix(filepath.Base(verified), "verify-") {
			_ = os.RemoveAll(verified)
		}
	}()
	verifiedApp, err := Extract(archive, verified, a)
	if err != nil {
		return err
	}
	trusted, err := Snapshot(verifiedApp)
	if err != nil {
		return err
	}
	if err = VerifyInventory(verifiedApp, s.StageInventory); err != nil {
		return errors.New("staging receipt differs from the signed archive")
	}
	if err = validatePackage(s.StageApp, m.Platform, s.StageVersion); err != nil {
		return err
	}
	return VerifyInventory(s.StageApp, trusted)
}

// Prepare marks a fully verified operation as waiting. Launching the independent
// worker is the CLI's responsibility; the GUI is never forcibly terminated.
func (m *Manager) Prepare(action string) error {
	lock, err := m.lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	s, err := m.load()
	if err != nil {
		return err
	}
	if s.Status == "waiting" {
		return errors.New("update is already waiting for application exit")
	}
	if s.RecoveryBackup != "" && action != "recover" {
		return errors.New("interrupted replacement requires recovery first")
	}
	if action == "install" {
		if err = m.verifyStage(s); err != nil {
			return err
		}
		b, err := m.build()
		if err != nil {
			return err
		}
		order, _ := CompareVersions(s.StageVersion, b.Version)
		if order <= 0 {
			return errors.New("staged version is not newer")
		}
	} else if action == "rollback" {
		if s.Backup == "" || len(s.BackupInventory) == 0 {
			return errors.New("no verified rollback is available")
		}
		if err = validatePackage(s.Backup, m.Platform, s.BackupVersion); err != nil {
			return err
		}
		if err = VerifyInventory(s.Backup, s.BackupInventory); err != nil {
			return err
		}
	} else if action == "recover" {
		if s.RecoveryBackup == "" || len(s.RecoveryInventory) == 0 {
			return errors.New("no recovery journal exists")
		}
	} else {
		return errors.New("invalid update action")
	}
	s.Status = "waiting"
	s.Error = ""
	s.WaitingAction = action
	s.OperationID = token()
	s.WaitUntil = time.Now().UTC().Add(10 * time.Minute).Format(time.RFC3339)
	if err = m.save(&s); err != nil {
		return err
	}
	m.preparedOperation = s.OperationID
	return nil
}
func (m *Manager) FailWaiting(operationID, message string) error {
	lock, err := m.lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	s, err := m.load()
	if err != nil {
		return err
	}
	if s.Status != "waiting" || operationID == "" || s.OperationID != operationID {
		return errors.New("update is no longer waiting")
	}
	s.Status = "failed"
	s.WaitingAction = ""
	s.OperationID = ""
	s.WaitUntil = ""
	s.Error = message
	return m.save(&s)
}
func (m *Manager) CancelWaiting() error {
	lock, err := m.lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	s, err := m.load()
	if err != nil {
		return err
	}
	if s.Status != "waiting" {
		return errors.New("no pending installation")
	}
	s.Status = "cancelled"
	s.WaitingAction = ""
	s.OperationID = ""
	s.WaitUntil = ""
	s.Error = "本次退出后安装已取消。"
	return m.save(&s)
}

// Apply runs only in the independent updater after the recorded GUI process has
// exited. Every source and backup is verified again before any directory move.
func (m *Manager) Apply(operationIDs ...string) error {
	operationID := m.preparedOperation
	if len(operationIDs) > 1 {
		return errors.New("invalid operation identity")
	}
	if len(operationIDs) == 1 {
		operationID = operationIDs[0]
	}
	lock, err := m.lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	s, err := m.load()
	if err != nil {
		return err
	}
	if s.Status != "waiting" || operationID == "" || s.OperationID != operationID {
		return errors.New("update was not explicitly scheduled")
	}
	if s.WaitingAction == "recover" {
		return m.recoverLocked(s)
	}
	b, err := m.build()
	if err != nil {
		return err
	}
	source, version, newInventory := s.StageApp, s.StageVersion, s.StageInventory
	if s.WaitingAction == "install" {
		if err = m.verifyStage(s); err != nil {
			return err
		}
		order, _ := CompareVersions(version, b.Version)
		if order <= 0 {
			return errors.New("downgrade refused")
		}
	} else if s.WaitingAction == "rollback" {
		source, version, newInventory = s.Backup, s.BackupVersion, s.BackupInventory
		if err = validatePackage(source, m.Platform, version); err != nil {
			return err
		}
		if err = VerifyInventory(source, newInventory); err != nil {
			return err
		}
	} else {
		return errors.New("invalid scheduled action")
	}
	oldInventory, err := Snapshot(m.Target)
	if err != nil {
		return err
	}
	backup := backupPath(m.Target, m.Platform)
	previous := s
	s.RecoveryBackup = backup
	s.RecoverySource = source
	s.RecoveryVersion = b.Version
	s.RecoveryInventory = oldInventory
	s.Status = "applying"
	if err = m.save(&s); err != nil {
		return err
	}
	restoredState := func() {
		previous.Status = "failed"
		previous.WaitingAction = ""
		previous.OperationID = ""
		previous.WaitUntil = ""
		previous.Error = "替换未完成，原版本已恢复。"
		_ = m.save(&previous)
	}
	if err = m.rename(m.Target, backup); err != nil {
		restoredState()
		return errors.New("cannot move running or protected application; close all NexoDesk processes and retry")
	}
	restore := func(cause error) error {
		if _, e := os.Lstat(m.Target); errors.Is(e, os.ErrNotExist) {
			if e = m.rename(backup, m.Target); e != nil {
				return errors.New("restore needs manual attention; original files remain in the backup directory")
			}
		}
		restoredState()
		return cause
	}
	if err = m.rename(source, m.Target); err != nil {
		return restore(errors.New("new version could not be moved; previous version restored"))
	}
	if err = VerifyInventory(m.Target, newInventory); err != nil {
		if e := m.rename(m.Target, source); e != nil {
			return errors.New("new version validation failed; both versions retained for recovery")
		}
		return restore(err)
	}
	s.Backup = backup
	s.BackupVersion = b.Version
	s.BackupInventory = oldInventory
	s.StageApp = ""
	s.StageInventory = nil
	s.StageVersion = ""
	s.Envelope = nil
	s.Status = "installed"
	s.Error = ""
	s.WaitingAction = ""
	s.OperationID = ""
	s.WaitUntil = ""
	s.RecoveryBackup = ""
	s.RecoverySource = ""
	s.RecoveryVersion = ""
	s.RecoveryInventory = nil
	if err = m.save(&s); err != nil {
		if e := m.rename(m.Target, source); e != nil {
			return errors.New("update journal failed; both versions retained")
		}
		return restore(err)
	}
	return nil
}

func (m *Manager) recoverLocked(s State) error {
	if s.RecoveryBackup == "" || len(s.RecoveryInventory) == 0 {
		return errors.New("missing recovery journal")
	}
	_, backupErr := os.Lstat(s.RecoveryBackup)
	if errors.Is(backupErr, os.ErrNotExist) {
		// Crash after writing the journal but before moving the original folder.
		if err := VerifyInventory(m.Target, s.RecoveryInventory); err != nil {
			return errors.New("original installation and backup need manual recovery")
		}
	} else {
		if backupErr != nil {
			return backupErr
		}
		if err := VerifyInventory(s.RecoveryBackup, s.RecoveryInventory); err != nil {
			return err
		}
		if _, err := os.Lstat(m.Target); err == nil {
			if _, err = os.Lstat(s.RecoverySource); !errors.Is(err, os.ErrNotExist) {
				return errors.New("recovery destination already exists; no files were replaced")
			}
			if _, err = readBuild(m.Target, m.Platform); err != nil {
				return err
			}
			if err = m.rename(m.Target, s.RecoverySource); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := m.rename(s.RecoveryBackup, m.Target); err != nil {
			return errors.New("original backup is retained; folder restoration failed")
		}
	}
	s.RecoveryBackup = ""
	s.RecoverySource = ""
	s.RecoveryVersion = ""
	s.RecoveryInventory = nil
	s.Status = "recovered"
	s.Error = "已恢复更新前版本。"
	s.WaitingAction = ""
	s.OperationID = ""
	s.WaitUntil = ""
	return m.save(&s)
}

// OpenState is restricted to the deterministic per-installation user-cache path.
// It is used by the detached worker, whose executable is outside the app folder.
func OpenState(path string) (*Manager, error) {
	data, err := safeRead(path, 16<<20)
	var s State
	if err != nil {
		return nil, err
	}
	if strictJSON(data, &s) != nil {
		return nil, errors.New("invalid update state")
	}
	dir, err := stateDirectory(s.Target)
	if err != nil || path != filepath.Join(dir, "state.json") {
		return nil, errors.New("update state path mismatch")
	}
	m := &Manager{Target: s.Target, Platform: s.Platform, StateDir: dir, Client: newClient(), rename: os.Rename}
	if _, err = m.load(); err != nil {
		return nil, err
	}
	return m, nil
}
func (m *Manager) StatePath() string           { return m.statePath() }
func (m *Manager) PreparedOperationID() string { return m.preparedOperation }
