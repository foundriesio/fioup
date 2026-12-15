// Copyright (c) Qualcomm Technologies, Inc. and/or its subsidiaries.
// SPDX-License-Identifier: BSD-3-Clause-Clear

// Package osupdate keeps the OS side of an update: one row per update on an
// OSTree device, keyed by composeapp's update ID, with the OS phase. The phase
// is written before each OS action, and Reconcile brings it back in line with
// the sysroot after a crash or a reboot.
package osupdate

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	_ "modernc.org/sqlite"
)

type (
	Phase string

	// Record is the OS side of one update.
	Record struct {
		UpdateID string
		TargetID string
		Version  int
		// FromHash is the booted commit when the update started.
		FromHash string
		// ToHash is the target's commit; FromHash for an apps-only update.
		ToHash string
		Phase  Phase
		// BootID is the boot_id when the deploy started; a different
		// boot_id later means the device rebooted since.
		BootID string
		// Bad marks a target the device rolled back from.
		Bad       bool
		Details   string
		CreatedAt time.Time
		UpdatedAt time.Time

		db string
	}
)

const (
	PhaseNone       Phase = "none"
	PhaseDeploying  Phase = "deploying"
	PhaseDeployed   Phase = "deployed"
	PhaseBooted     Phase = "booted"
	PhaseRolledBack Phase = "rolled_back"
	PhaseFailed     Phase = "failed"
	PhaseCanceled   Phase = "canceled"
)

var ErrNotFound = errors.New("no OS update record found")

const columns = `update_id, target_id, version, from_hash, to_hash, phase,
	boot_id, bad, details, created_at, updated_at`

// IsOSUpdate reports whether the update changes the OS.
func (r *Record) IsOSUpdate() bool {
	return r.FromHash != r.ToHash
}

// CreateTable creates the os_updates table in the database at dbPath.
func CreateTable(dbPath string) error {
	return withDB(dbPath, func(db *sql.DB) error {
		_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS os_updates (
	update_id  TEXT PRIMARY KEY,
	target_id  TEXT NOT NULL,
	version    INTEGER NOT NULL,
	from_hash  TEXT NOT NULL,
	to_hash    TEXT NOT NULL,
	phase      TEXT NOT NULL,
	boot_id    TEXT NOT NULL DEFAULT '',
	bad        INTEGER NOT NULL DEFAULT 0,
	details    TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS os_updates_to_hash ON os_updates(to_hash);`)
		if err != nil {
			return fmt.Errorf("failed to create os_updates table: %w", err)
		}
		return nil
	})
}

// New returns a record for a new update, in PhaseNone, to be added with Insert.
func New(dbPath, updateID, targetID string, version int, fromHash, toHash string) *Record {
	return &Record{
		UpdateID: updateID,
		TargetID: targetID,
		Version:  version,
		FromHash: fromHash,
		ToHash:   toHash,
		Phase:    PhaseNone,
		db:       dbPath,
	}
}

// Insert adds the record, unless a record for its update ID exists: running
// Init again keeps the existing record and its phase.
func (r *Record) Insert() error {
	now := time.Now()
	r.CreatedAt, r.UpdatedAt = now, now
	return withDB(r.db, func(db *sql.DB) error {
		_, err := db.Exec(`INSERT OR IGNORE INTO os_updates (`+columns+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			r.UpdateID, r.TargetID, r.Version, r.FromHash, r.ToHash, string(r.Phase),
			r.BootID, r.Bad, r.Details, now.UnixMilli(), now.UnixMilli())
		if err != nil {
			return fmt.Errorf("failed to insert OS update %s: %w", r.UpdateID, err)
		}
		return nil
	})
}

// Save writes the record's phase, boot ID, bad flag and details. SQLite makes
// the change durable before Save returns.
func (r *Record) Save() error {
	r.UpdatedAt = time.Now()
	return withDB(r.db, func(db *sql.DB) error {
		res, err := db.Exec(`UPDATE os_updates SET phase = ?, boot_id = ?, bad = ?, details = ?,
			updated_at = ? WHERE update_id = ?`,
			string(r.Phase), r.BootID, r.Bad, r.Details, r.UpdatedAt.UnixMilli(), r.UpdateID)
		if err != nil {
			return fmt.Errorf("failed to save OS update %s: %w", r.UpdateID, err)
		}
		if n, err := res.RowsAffected(); err == nil && n == 0 {
			return fmt.Errorf("failed to save OS update %s: %w", r.UpdateID, ErrNotFound)
		}
		return nil
	})
}

// Get returns the record of an update.
func Get(dbPath, updateID string) (*Record, error) {
	return queryOne(dbPath, `WHERE update_id = ?`, updateID)
}

// Current returns the newest record whose OS change is under way or applied:
// deploying, deployed or booted.
func Current(dbPath string) (*Record, error) {
	return queryOne(dbPath, `WHERE phase IN (?, ?, ?) ORDER BY created_at DESC, rowid DESC LIMIT 1`,
		string(PhaseDeploying), string(PhaseDeployed), string(PhaseBooted))
}

// First returns the oldest record: its FromHash is the commit the device ran
// before fioup changed the OS.
func First(dbPath string) (*Record, error) {
	return queryOne(dbPath, `ORDER BY created_at ASC, rowid ASC LIMIT 1`)
}

// ByHash returns the newest record of an update to the given commit.
func ByHash(dbPath, hash string) (*Record, error) {
	return queryOne(dbPath, `WHERE to_hash = ? ORDER BY created_at DESC, rowid DESC LIMIT 1`, hash)
}

// IsBad reports whether the device rolled back from the target.
func IsBad(dbPath, targetID string) (bool, error) {
	var bad bool
	err := withDB(dbPath, func(db *sql.DB) error {
		return db.QueryRow(`SELECT EXISTS(SELECT 1 FROM os_updates WHERE target_id = ? AND bad = 1)`,
			targetID).Scan(&bad)
	})
	if err != nil {
		return false, fmt.Errorf("failed to check if target %s is bad: %w", targetID, err)
	}
	return bad, nil
}

// CountFailed returns how many OS updates to the target failed since the last
// one the device booted.
func CountFailed(dbPath, targetID string) (int, error) {
	var count int
	err := withDB(dbPath, func(db *sql.DB) error {
		return db.QueryRow(`SELECT COUNT(*) FROM os_updates WHERE target_id = ?1 AND phase = ?2 AND rowid >
			(SELECT COALESCE(MAX(rowid), 0) FROM os_updates WHERE target_id = ?1 AND phase = ?3)`,
			targetID, string(PhaseFailed), string(PhaseBooted)).Scan(&count)
	})
	if err != nil {
		return 0, fmt.Errorf("failed to count the failed OS updates to target %s: %w", targetID, err)
	}
	return count, nil
}

func queryOne(dbPath, where string, args ...any) (*Record, error) {
	r := &Record{db: dbPath}
	err := withDB(dbPath, func(db *sql.DB) error {
		var phase string
		var created, updated int64
		err := db.QueryRow(`SELECT `+columns+` FROM os_updates `+where, args...).Scan(
			&r.UpdateID, &r.TargetID, &r.Version, &r.FromHash, &r.ToHash, &phase,
			&r.BootID, &r.Bad, &r.Details, &created, &updated)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("failed to read OS update: %w", err)
		}
		r.Phase = Phase(phase)
		r.CreatedAt, r.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r, nil
}

func withDB(dbPath string, fn func(*sql.DB) error) error {
	// Wait for a lock held by another connection, such as the event sender's.
	db, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return fmt.Errorf("failed to open database: %w", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			slog.Error("failed to close database", "error", err)
		}
	}()
	return fn(db)
}
