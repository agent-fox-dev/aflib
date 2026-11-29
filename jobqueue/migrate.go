package jobqueue

import (
	"database/sql"
	"fmt"
)

// MigrateProgress adds the progress TEXT column to the jobs table.
// This migration is idempotent: if the column already exists, it is a no-op.
//
// The progress column stores intermediate JSON data written during job execution
// (e.g., rebuild patch results as they complete). Existing rows receive NULL.
func MigrateProgress(db *sql.DB) error {
	return addColumnIfMissing(db, "MigrateProgress", "progress", "progress TEXT")
}

// MigrateGroupKey adds the group_key TEXT NOT NULL DEFAULT ” column to the
// jobs table. This migration is idempotent: if the column already exists,
// it is a no-op.
//
// Existing rows receive group_key = ” (the column default), preserving
// backward compatibility for job types that do not use group serialization.
func MigrateGroupKey(db *sql.DB) error {
	return addColumnIfMissing(db, "MigrateGroupKey", "group_key", "group_key TEXT NOT NULL DEFAULT ''")
}

// addColumnIfMissing adds column to the jobs table with the definition def,
// unless it is there already. op names the migration in its errors.
func addColumnIfMissing(db *sql.DB, op, column, def string) error {
	if db == nil {
		return nil
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info('jobs') WHERE name = ?", column).Scan(&n); err != nil {
		return fmt.Errorf("jobqueue: %s: %w", op, err)
	}
	if n > 0 {
		return nil
	}
	if _, err := db.Exec("ALTER TABLE jobs ADD COLUMN " + def); err != nil {
		return fmt.Errorf("jobqueue: %s: alter table: %w", op, err)
	}
	return nil
}
