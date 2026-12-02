package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS enrollment_tokens (hash TEXT PRIMARY KEY, expires_at INTEGER NOT NULL, used INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS devices (
 id TEXT PRIMARY KEY, name TEXT NOT NULL, hostname TEXT NOT NULL, os TEXT NOT NULL,
 rustdesk_id TEXT NOT NULL, agent_version TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE,
 last_seen_at INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL,
 revoked INTEGER NOT NULL DEFAULT 0, power_enabled INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS commands (
 id TEXT PRIMARY KEY, device_id TEXT NOT NULL REFERENCES devices(id), action TEXT NOT NULL,
 request_id TEXT NOT NULL UNIQUE, created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL,
 signature TEXT NOT NULL, allow_power INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL, result TEXT NOT NULL DEFAULT '', updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS commands_pending ON commands(device_id,status,created_at);
CREATE TABLE IF NOT EXISTS audit_logs (id INTEGER PRIMARY KEY AUTOINCREMENT, created_at INTEGER NOT NULL, action TEXT NOT NULL, device_id TEXT NOT NULL, detail TEXT NOT NULL);
PRAGMA user_version=1;
`

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashToken(token string) string {
	b := sha256.Sum256([]byte(token))
	return hex.EncodeToString(b[:])
}

func openStore(dir, initialPassword string) (*sql.DB, ed25519.PrivateKey, []byte, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, nil, nil, err
	}
	path, err := filepath.Abs(filepath.Join(dir, "nexodesk.db"))
	if err != nil {
		return nil, nil, nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, nil, nil, err
	}
	f.Close()
	db, err := sql.Open("sqlite", filepath.ToSlash(path))
	if err != nil {
		return nil, nil, nil, err
	}
	db.SetMaxOpenConns(1)
	ok := false
	defer func() {
		if !ok {
			db.Close()
		}
	}()
	for _, query := range []string{"PRAGMA journal_mode=WAL", "PRAGMA synchronous=FULL", "PRAGMA foreign_keys=ON", "PRAGMA busy_timeout=5000", schema} {
		if _, err = db.Exec(query); err != nil {
			return nil, nil, nil, err
		}
	}
	if err := migrateStore(db); err != nil {
		return nil, nil, nil, err
	}
	var passwordHash string
	err = db.QueryRow("SELECT value FROM settings WHERE key='password_hash'").Scan(&passwordHash)
	if errors.Is(err, sql.ErrNoRows) {
		if len(initialPassword) < 16 || len(initialPassword) > 72 {
			return nil, nil, nil, errors.New("首次启动需要 NEXODESK_ADMIN_PASSWORD（16–72 字节）")
		}
		h, e := bcrypt.GenerateFromPassword([]byte(initialPassword), bcrypt.DefaultCost)
		if e != nil {
			return nil, nil, nil, e
		}
		passwordHash = string(h)
		_, err = db.Exec("INSERT INTO settings(key,value) VALUES('password_hash',?)", passwordHash)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	var encodedKey string
	err = db.QueryRow("SELECT value FROM settings WHERE key='signing_key'").Scan(&encodedKey)
	if errors.Is(err, sql.ErrNoRows) {
		_, key, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			return nil, nil, nil, e
		}
		encodedKey = base64.StdEncoding.EncodeToString(key)
		_, err = db.Exec("INSERT INTO settings(key,value) VALUES('signing_key',?)", encodedKey)
	}
	if err != nil {
		return nil, nil, nil, err
	}
	key, err := base64.StdEncoding.DecodeString(encodedKey)
	if err != nil || len(key) != ed25519.PrivateKeySize {
		return nil, nil, nil, errors.New("invalid persisted signing key")
	}
	ok = true
	return db, ed25519.PrivateKey(key), []byte(passwordHash), nil
}

// audit stores only operational metadata, never credentials or request bodies.
func (s *Server) audit(action, deviceID, detail string) {
	_, err := s.db.Exec("INSERT INTO audit_logs(created_at,action,device_id,detail) VALUES(?,?,?,?)", time.Now().Unix(), action, deviceID, detail)
	if err != nil {
		s.logger.Printf("audit write failed: %v", err)
	}
	_, _ = s.db.Exec("DELETE FROM audit_logs WHERE id <= (SELECT coalesce(max(id),0)-5000 FROM audit_logs)")
}

func (s *Server) sweep() error {
	now := time.Now().Unix()
	_, err := s.db.Exec(`UPDATE commands SET status='expired', result='指令未在有效期内送达', updated_at=? WHERE status='queued' AND expires_at<=?`, now, now)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`UPDATE commands SET status='unknown', result='未收到执行回执；不会自动重试', updated_at=? WHERE status='dispatched' AND expires_at+60<=?`, now, now)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("DELETE FROM enrollment_tokens WHERE expires_at<?", now-3600)
	return err
}
