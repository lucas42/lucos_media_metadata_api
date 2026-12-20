package main

import (
	"database/sql"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"sort"
	"sync/atomic"

	"github.com/jmoiron/sqlx"
	"github.com/mattn/go-sqlite3"
)

// walSizeLimit caps the WAL file left on disk after a reset (SQLite otherwise keeps its high-water mark).
const walSizeLimit = 64 * 1024 * 1024

// journal_size_limit is per-connection and has no DSN parameter, so set it on every new connection.
func init() {
	sql.Register("sqlite3_walcap", &sqlite3.SQLiteDriver{
		ConnectHook: func(conn *sqlite3.SQLiteConn) error {
			_, err := conn.Exec(fmt.Sprintf("PRAGMA journal_size_limit=%d;", walSizeLimit), nil)
			return err
		},
	})
}

//go:embed migrations/*.sql
var migrationsFS embed.FS

/**
 * A struct for wrapping a database
 */
type Datastore struct {
	DB *sqlx.DB
	Loganne LoganneInterface
	ManagerOrigin string
	// infoCache holds a pointer to the most recently computed /_info metrics snapshot.
	// It is a pointer to an atomic so it remains valid when Datastore is copied by value.
	infoCache *atomic.Pointer[InfoMetricsSnapshot]
}

func DBInit(dbpath string, loganne LoganneInterface) (database Datastore) {
	db := sqlx.MustConnect("sqlite3_walcap", dbpath+"?_busy_timeout=10000&_foreign_keys=1")
	database = Datastore{DB: db, Loganne: loganne, infoCache: new(atomic.Pointer[InfoMetricsSnapshot])}
	database.DB.MustExec("PRAGMA journal_mode=WAL;")
	database.truncateWAL()
	database.applyMigrations()
	return
}

// truncateWAL shrinks an already-oversized WAL at startup. Best-effort: a blocking reader just
// makes it report busy, which is logged rather than treated as a failure.
func (store Datastore) truncateWAL() {
	var busy, walFrames, checkpointed int
	if err := store.DB.QueryRow("PRAGMA wal_checkpoint(TRUNCATE);").Scan(&busy, &walFrames, &checkpointed); err != nil {
		slog.Warn("WAL truncate checkpoint failed", slog.Any("error", err))
		return
	}
	slog.Info("WAL truncate checkpoint", slog.Int("busy", busy), slog.Int("walFrames", walFrames), slog.Int("checkpointed", checkpointed))
}

// applyMigrations applies all pending embedded SQL migration files in lexical order.
func (store Datastore) applyMigrations() {
	store.applyMigrationsFromFS(migrationsFS, "migrations/*.sql")
}

// applyMigrationsFromFS is the testable core of the migration runner.
// It creates the schema_migrations table if absent, then applies any not-yet-recorded
// migrations matched by pattern in migFS, in lexical order.
// Each migration and its schema_migrations record are written in a single transaction
// so "applied" and "recorded" are always atomic. Any failure panics — the process must
// not start serving traffic on a half-migrated schema.
func (store Datastore) applyMigrationsFromFS(migFS fs.FS, pattern string) {
	store.DB.MustExec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version    TEXT PRIMARY KEY,
		applied_at TEXT NOT NULL DEFAULT (datetime('now'))
	)`)
	files, err := fs.Glob(migFS, pattern)
	if err != nil {
		panic(err)
	}
	sort.Strings(files)
	for _, f := range files {
		version := filepath.Base(f)
		// SELECT EXISTS always returns exactly one row (0 or 1); no sql.ErrNoRows
		// special-casing, and no driver-dependent integer-to-bool coercion.
		var exists int
		if err := store.DB.Get(&exists, "SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version = ?)", version); err != nil {
			panic(err)
		}
		if exists == 1 {
			continue
		}
		sqlText, err := fs.ReadFile(migFS, f)
		if err != nil {
			panic(err)
		}
		slog.Info("Applying migration", slog.String("version", version))
		tx := store.DB.MustBegin()
		tx.MustExec(string(sqlText))
		tx.MustExec("INSERT INTO schema_migrations (version) VALUES (?)", version)
		if err := tx.Commit(); err != nil {
			panic(err) // fail loud; do not start half-migrated
		}
	}
}

