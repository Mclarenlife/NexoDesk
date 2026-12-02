package server

import (
	"database/sql"
	"fmt"
)

// Additive migration: existing password hashes, signing keys, devices and
// command ledgers are never replaced or reinitialized.
func migrateStore(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, item := range []struct{ table, name, definition string }{
		{"devices", "favorite", "INTEGER NOT NULL DEFAULT 0"},
		{"devices", "wol_enabled", "INTEGER NOT NULL DEFAULT 0"},
		{"commands", "wake_target", "TEXT NOT NULL DEFAULT ''"},
		{"commands", "wake_mac", "TEXT NOT NULL DEFAULT ''"},
		{"commands", "wake_broadcast", "TEXT NOT NULL DEFAULT ''"},
	} {
		rows, e := tx.Query("PRAGMA table_info(" + item.table + ")")
		if e != nil {
			return e
		}
		exists := false
		for rows.Next() {
			var cid, notnull, pk int
			var name, kind string
			var def any
			if e = rows.Scan(&cid, &name, &kind, &notnull, &def, &pk); e != nil {
				rows.Close()
				return e
			}
			exists = exists || name == item.name
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			return e
		}
		if !exists {
			if _, e = tx.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", item.table, item.name, item.definition)); e != nil {
				return e
			}
		}
	}
	for _, query := range []string{
		`CREATE TABLE IF NOT EXISTS trusted_devices (id TEXT PRIMARY KEY,name TEXT NOT NULL,token_hash TEXT NOT NULL UNIQUE,created_at INTEGER NOT NULL,last_used_at INTEGER NOT NULL DEFAULT 0,expires_at INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS wake_profiles (device_id TEXT PRIMARY KEY REFERENCES devices(id),gateway_id TEXT NOT NULL REFERENCES devices(id),mac TEXT NOT NULL,broadcast TEXT NOT NULL)`,
		`PRAGMA user_version=2`,
	} {
		if _, err = tx.Exec(query); err != nil {
			return err
		}
	}
	return tx.Commit()
}
