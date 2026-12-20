package main

import (
	"database/sql"
	"context"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/jmoiron/sqlx"
)

func TestDatabaseWALMode(test *testing.T) {
	dbpath := "testwalmode.sqlite"
	os.Remove(dbpath)
	db := DBInit(dbpath, MockLoganne{})
	var journalMode string
	db.DB.Get(&journalMode, "PRAGMA journal_mode")
	assertEqual(test, "journal mode", "wal", journalMode)
	os.Remove(dbpath)
}

func TestDatabaseSetup(test *testing.T) {
	dbpath := "testdb.sqlite"
	os.Remove(dbpath)
	db := DBInit(dbpath, MockLoganne{})
	for _, table := range []string{"track", "predicate", "tag", "collection", "collection_track", "album", "artist", "schema_migrations"} {
		if !db.TableExists(table) {
			test.Errorf("table %q not created", table)
		}
	}
	if db.TableExists("global") {
		test.Error("Unused `global` table created")
	}
	if db.TableExists("moo-moo head") {
		test.Error("Unexpected table created")
	}
	os.Remove(dbpath)
}

func TestFreshDatabaseAllowsMultipleTagValues(test *testing.T) {
	dbpath := "testfresh.sqlite"
	os.Remove(dbpath)
	datastore := DBInit(dbpath, MockLoganne{})

	datastore.DB.MustExec(`INSERT INTO track(id, url, fingerprint, duration) VALUES(1, 'http://example.com/t1', 'fp1', 100)`)
	datastore.DB.MustExec(`INSERT INTO predicate(id) VALUES('composer')`)
	datastore.DB.MustExec(`INSERT INTO tag(trackid, predicateid, value) VALUES(1, 'composer', 'Bach')`)
	datastore.DB.MustExec(`INSERT INTO tag(trackid, predicateid, value) VALUES(1, 'composer', 'Mozart')`)

	var count int
	datastore.DB.Get(&count, "SELECT COUNT(*) FROM tag WHERE trackid = 1 AND predicateid = 'composer'")
	assertEqual(test, "multiple composer tags allowed", 2, count)

	os.Remove(dbpath)
}

func TestUpdateTagDeletesAndInserts(test *testing.T) {
	dbpath := "testupdatetag.sqlite"
	os.Remove(dbpath)
	datastore := DBInit(dbpath, MockLoganne{})

	datastore.DB.MustExec(`INSERT INTO track(id, url, fingerprint, duration) VALUES(1, 'http://example.com/t1', 'fp1', 100)`)
	datastore.DB.MustExec(`INSERT INTO predicate(id) VALUES('title')`)
	datastore.DB.MustExec(`INSERT INTO tag(trackid, predicateid, value) VALUES(1, 'title', 'Old Title')`)

	err := datastore.updateTag(1, "title", "New Title")
	if err != nil {
		test.Fatalf("updateTag failed: %v", err)
	}

	value, err := datastore.getTagValue(1, "title")
	if err != nil {
		test.Fatalf("getTagValue failed: %v", err)
	}
	assertEqual(test, "tag should be updated", "New Title", value)

	// Verify only one row exists (not duplicated)
	var count int
	datastore.DB.Get(&count, "SELECT COUNT(*) FROM tag WHERE trackid = 1 AND predicateid = 'title'")
	assertEqual(test, "should have exactly one row", 1, count)

	os.Remove(dbpath)
}

func TestUpdateTagSplitsCSVForMultiValuePredicate(test *testing.T) {
	dbpath := "testupdatetagmulti.sqlite"
	os.Remove(dbpath)
	datastore := DBInit(dbpath, MockLoganne{})

	datastore.DB.MustExec(`INSERT INTO track(id, url, fingerprint, duration) VALUES(1, 'http://example.com/t1', 'fp1', 100)`)
	datastore.DB.MustExec(`INSERT INTO predicate(id) VALUES('language')`)

	err := datastore.updateTag(1, "language", "en,fr,de")
	if err != nil {
		test.Fatalf("updateTag failed: %v", err)
	}

	// Should have 3 separate rows, not one CSV row
	var rowCount int
	datastore.DB.Get(&rowCount, "SELECT COUNT(*) FROM tag WHERE trackid = 1 AND predicateid = 'language'")
	assertEqual(test, "should have 3 separate rows", 3, rowCount)

	// Verify individual values
	var values []string
	datastore.DB.Select(&values, "SELECT value FROM tag WHERE trackid = 1 AND predicateid = 'language' ORDER BY rowid")
	if len(values) != 3 {
		test.Fatalf("Expected 3 values, got %d", len(values))
	}
	assertEqual(test, "first value", "en", values[0])
	assertEqual(test, "second value", "fr", values[1])
	assertEqual(test, "third value", "de", values[2])

	os.Remove(dbpath)
}

func TestUpdateTagDoesNotSplitCSVForSingleValuePredicate(test *testing.T) {
	dbpath := "testupdatetagsingle.sqlite"
	os.Remove(dbpath)
	datastore := DBInit(dbpath, MockLoganne{})

	datastore.DB.MustExec(`INSERT INTO track(id, url, fingerprint, duration) VALUES(1, 'http://example.com/t1', 'fp1', 100)`)
	datastore.DB.MustExec(`INSERT INTO predicate(id) VALUES('title')`)

	// title is not a multi-value predicate, so commas should be preserved as-is
	err := datastore.updateTag(1, "title", "Hello, World")
	if err != nil {
		test.Fatalf("updateTag failed: %v", err)
	}

	var rowCount int
	datastore.DB.Get(&rowCount, "SELECT COUNT(*) FROM tag WHERE trackid = 1 AND predicateid = 'title'")
	assertEqual(test, "should have exactly one row", 1, rowCount)

	value, err := datastore.getTagValue(1, "title")
	if err != nil {
		test.Fatalf("getTagValue failed: %v", err)
	}
	assertEqual(test, "value should include comma", "Hello, World", value)

	os.Remove(dbpath)
}

func TestUpdateTagSplitsCSVTrimsWhitespace(test *testing.T) {
	dbpath := "testupdatetagtrim.sqlite"
	os.Remove(dbpath)
	datastore := DBInit(dbpath, MockLoganne{})

	datastore.DB.MustExec(`INSERT INTO track(id, url, fingerprint, duration) VALUES(1, 'http://example.com/t1', 'fp1', 100)`)
	datastore.DB.MustExec(`INSERT INTO predicate(id) VALUES('mentions')`)

	err := datastore.updateTag(1, "mentions", " alice , bob , ")
	if err != nil {
		test.Fatalf("updateTag failed: %v", err)
	}

	var values []string
	datastore.DB.Select(&values, "SELECT value FROM tag WHERE trackid = 1 AND predicateid = 'mentions' ORDER BY rowid")
	if len(values) != 2 {
		test.Fatalf("Expected 2 values, got %d: %v", len(values), values)
	}
	assertEqual(test, "first value trimmed", "alice", values[0])
	assertEqual(test, "second value trimmed", "bob", values[1])

	os.Remove(dbpath)
}

// ─── Migration Runner Tests ───────────────────────────────────────────────────

// TestMigrationRunnerBaseline verifies that DBInit on a fresh database applies
// 0001_baseline.sql and records it in schema_migrations.
func TestMigrationRunnerBaseline(test *testing.T) {
	dbpath := "testmigrationrunner.sqlite"
	os.Remove(dbpath)
	db := DBInit(dbpath, MockLoganne{})

	if !db.TableExists("schema_migrations") {
		test.Fatal("schema_migrations table not created")
	}

	var exists int
	db.DB.Get(&exists, "SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version = '0001_baseline.sql')")
	if exists != 1 {
		test.Error("0001_baseline.sql not recorded in schema_migrations")
	}

	for _, table := range []string{"track", "predicate", "tag", "collection", "collection_track", "album", "artist"} {
		if !db.TableExists(table) {
			test.Errorf("table %q missing after baseline migration", table)
		}
	}

	os.Remove(dbpath)
}

// TestMigrationRunnerIdempotent verifies that calling DBInit twice does not
// re-apply migrations or create duplicate records in schema_migrations.
func TestMigrationRunnerIdempotent(test *testing.T) {
	dbpath := "testmigrationrunneridempotent.sqlite"
	os.Remove(dbpath)
	DBInit(dbpath, MockLoganne{}) // first boot
	db := DBInit(dbpath, MockLoganne{}) // second boot

	var count int
	db.DB.Get(&count, "SELECT COUNT(*) FROM schema_migrations WHERE version = '0001_baseline.sql'")
	if count != 1 {
		test.Errorf("expected exactly 1 schema_migrations record for 0001_baseline.sql after two boots, got %d", count)
	}

	os.Remove(dbpath)
}

// TestMigrationRunnerOrdering verifies that multiple migrations are applied in
// lexical order and each recorded exactly once, with idempotent re-run.
func TestMigrationRunnerOrdering(test *testing.T) {
	dbpath := "testmigrationrunnerordering.sqlite"
	os.Remove(dbpath)
	db := sqlx.MustConnect("sqlite3", dbpath+"?_busy_timeout=10000")
	db.MustExec("PRAGMA journal_mode=WAL;")
	db.MustExec("PRAGMA foreign_keys = ON;")
	store := Datastore{DB: db, Loganne: MockLoganne{}, infoCache: new(atomic.Pointer[InfoMetricsSnapshot])}

	// Two migrations: create a table, then add a column — order matters.
	testFS := fstest.MapFS{
		"0001_create.sql": &fstest.MapFile{Data: []byte(`CREATE TABLE IF NOT EXISTS migtest (id INTEGER PRIMARY KEY);`)},
		"0002_add_col.sql": &fstest.MapFile{Data: []byte(`ALTER TABLE migtest ADD COLUMN label TEXT;`)},
	}

	store.applyMigrationsFromFS(testFS, "*.sql")

	// Both migrations recorded
	var count int
	store.DB.Get(&count, "SELECT COUNT(*) FROM schema_migrations")
	assertEqual(test, "both migrations recorded", 2, count)

	// Table and column both created in the right order
	if !store.TableExists("migtest") {
		test.Error("migtest table not created by 0001_create.sql")
	}
	if !store.ColExists("migtest", "label") {
		test.Error("label column not added by 0002_add_col.sql")
	}

	// Re-running is idempotent — no duplicate records
	store.applyMigrationsFromFS(testFS, "*.sql")
	store.DB.Get(&count, "SELECT COUNT(*) FROM schema_migrations")
	assertEqual(test, "still 2 records after idempotent re-run", 2, count)

	os.Remove(dbpath)
}

// TestForeignKeysEnforcedOnEveryPooledConnection verifies the foreign_keys pragma
// (which is per-connection in SQLite) applies to each connection the pool opens.
func TestForeignKeysEnforcedOnEveryPooledConnection(test *testing.T) {
	dbpath := "testforeignkeys.sqlite"
	os.Remove(dbpath)
	defer os.Remove(dbpath)
	store := DBInit(dbpath, MockLoganne{})

	ctx := context.Background()
	var conns []*sqlx.Conn
	for i := 0; i < 3; i++ {
		conn, err := store.DB.Connx(ctx)
		if err != nil {
			test.Fatalf("couldn't open pooled connection %d: %v", i, err)
		}
		defer conn.Close()
		conns = append(conns, conn)
	}
	for i, conn := range conns {
		_, err := conn.ExecContext(ctx, "INSERT INTO collection_track (collectionslug, trackid) VALUES ('no-such-collection', 999999)")
		if err == nil {
			test.Errorf("connection %d: foreign-key-violating insert succeeded, expected it to be rejected", i)
		}
	}
}

func TestTrackLookupsUseIndexes(test *testing.T) {
	dbpath := "testlookupindexes.sqlite"
	os.Remove(dbpath)
	defer os.Remove(dbpath)
	datastore := DBInit(dbpath, MockLoganne{})

	queries := map[string]string{
		"tag_trackid":              "SELECT * FROM tag WHERE trackid = ?",
		"collection_track_trackid": "SELECT slug, name, icon FROM collection_track LEFT JOIN collection ON collection_track.collectionslug = collection.slug WHERE collection_track.trackid = ?",
	}
	for index, query := range queries {
		var plan []string
		rows, err := datastore.DB.Query("EXPLAIN QUERY PLAN "+query, 1)
		if err != nil {
			test.Fatal(err)
		}
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				test.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		found := false
		for _, detail := range plan {
			if strings.Contains(detail, "USING INDEX "+index) {
				found = true
			}
		}
		if !found {
			test.Errorf("query not using index %s; plan: %v", index, plan)
		}
	}
}

// TestFestivalCollectionsCopiedToAssociatedWith runs the 0004 migration SQL against seeded data
// and checks the exact resulting associatedWith rows, and that re-running adds nothing.
func TestFestivalCollectionsCopiedToAssociatedWith(test *testing.T) {
	dbpath := "testfestivalcopy.sqlite"
	os.Remove(dbpath)
	defer os.Remove(dbpath)
	db := DBInit(dbpath, MockLoganne{})

	const xmas = "https://eolas.l42.eu/metadata/festival/1/"
	const hall = "https://eolas.l42.eu/metadata/festival/2/"
	const esc = "https://eolas.l42.eu/metadata/festival/43/"
	for id := 1; id <= 9; id++ {
		db.DB.MustExec(`INSERT INTO track(id, url, fingerprint, duration) VALUES(?, ?, ?, 100)`, id, fmt.Sprintf("http://example.com/t%d", id), fmt.Sprintf("fp%d", id))
	}
	db.DB.MustExec(`INSERT OR IGNORE INTO predicate(id) VALUES('about'), ('mentions')`)
	db.DB.MustExec(`INSERT INTO collection(slug, name) VALUES('christmas', 'Christmas'), ('halloween', 'Halloween'), ('eurovision', 'Eurovision'), ('other', 'Other')`)
	// 1: plain christmas; 2: christmas + already about; 3: christmas + mentions only;
	// 4: christmas + already associatedWith; 5: halloween; 6: eurovision; 7: in both christmas and halloween;
	// 8: eurovision + already about it; 9: in a collection with no festival mapping
	db.DB.MustExec(`INSERT INTO collection_track(collectionslug, trackid) VALUES
		('christmas', '1'), ('christmas', '2'), ('christmas', '3'), ('christmas', '4'),
		('halloween', '5'), ('eurovision', '6'), ('christmas', '7'), ('halloween', '7'), ('eurovision', '8'), ('other', '9')`)
	db.DB.MustExec(`INSERT INTO tag(trackid, predicateid, value, uri) VALUES
		('2', 'about', 'Christmas', ?), ('3', 'mentions', 'Christmas', ?), ('4', 'associatedWith', 'Christmas', ?), ('8', 'about', 'Eurovision Song Contest', ?)`, xmas, xmas, xmas, esc)

	sqlText, err := migrationsFS.ReadFile("migrations/0004_copy_festival_collections_to_associated_with.sql")
	if err != nil {
		test.Fatal(err)
	}
	collect := func() []string {
		var rows []string
		if err := db.DB.Select(&rows, `SELECT trackid || '|' || predicateid || '|' || value || '|' || uri FROM tag ORDER BY trackid, predicateid, uri`); err != nil {
			test.Fatal(err)
		}
		return rows
	}
	db.DB.MustExec(string(sqlText))
	expected := []string{
		"1|associatedWith|Christmas|" + xmas,
		"2|about|Christmas|" + xmas,
		"3|associatedWith|Christmas|" + xmas,
		"3|mentions|Christmas|" + xmas,
		"4|associatedWith|Christmas|" + xmas,
		"5|associatedWith|Hallowe'en|" + hall,
		"6|associatedWith|Eurovision Song Contest|" + esc,
		"7|associatedWith|Christmas|" + xmas,
		"7|associatedWith|Hallowe'en|" + hall,
		"8|about|Eurovision Song Contest|" + esc,
	}
	first := collect()
	assertEqual(test, "rows after first run", strings.Join(expected, "\n"), strings.Join(first, "\n"))

	db.DB.MustExec(string(sqlText))
	assertEqual(test, "rows after second run", strings.Join(first, "\n"), strings.Join(collect(), "\n"))

	var count int
	db.DB.Get(&count, `SELECT COUNT(*) FROM collection_track`)
	assertEqual(test, "collections untouched", 10, count)
}

func TestJournalSizeLimitOnEveryConnection(test *testing.T) {
	dbpath := "testjournallimit.sqlite"
	os.Remove(dbpath)
	defer os.Remove(dbpath)
	db := DBInit(dbpath, MockLoganne{})
	ctx := context.Background()
	// Hold two connections at once so the pool has to open a second one.
	var conns []*sql.Conn
	for i := 0; i < 2; i++ {
		conn, err := db.DB.Conn(ctx)
		if err != nil {
			test.Fatal(err)
		}
		defer conn.Close()
		conns = append(conns, conn)
	}
	for i, conn := range conns {
		var limit int
		if err := conn.QueryRowContext(ctx, "PRAGMA journal_size_limit").Scan(&limit); err != nil {
			test.Fatal(err)
		}
		assertEqual(test, fmt.Sprintf("journal_size_limit on connection %d", i), walSizeLimit, limit)
	}
}

func TestStartupTruncatesOversizedWAL(test *testing.T) {
	dbpath := "testwaltruncate.sqlite"
	os.Remove(dbpath)
	defer os.Remove(dbpath)
	defer os.Remove(dbpath + "-wal")
	defer os.Remove(dbpath + "-shm")
	// Leave a populated WAL behind: autocheckpoint off, connection kept open so it isn't cleaned up on close.
	raw, err := sql.Open("sqlite3", dbpath)
	if err != nil {
		test.Fatal(err)
	}
	defer raw.Close()
	raw.SetMaxOpenConns(1)
	for _, stmt := range []string{"PRAGMA journal_mode=WAL", "PRAGMA wal_autocheckpoint=0", "CREATE TABLE junk(v BLOB)", "INSERT INTO junk VALUES(randomblob(500000))"} {
		if _, err := raw.Exec(stmt); err != nil {
			test.Fatal(err)
		}
	}
	before, err := os.Stat(dbpath + "-wal")
	if err != nil || before.Size() == 0 {
		test.Fatalf("expected a non-empty WAL before startup, got %v (err %v)", before, err)
	}
	DBInit(dbpath, MockLoganne{})
	after, err := os.Stat(dbpath + "-wal")
	if err != nil {
		test.Fatal(err)
	}
	// Migrations write a little into the fresh WAL after the truncate, so compare rather than expect zero.
	if after.Size() >= before.Size() {
		test.Errorf("expected startup to shrink the WAL, was %d bytes, now %d", before.Size(), after.Size())
	}
}
