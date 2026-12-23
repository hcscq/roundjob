package pg

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestSplitSQL(t *testing.T) {
	script := `
-- comment with ; semicolon inside
/* block comment ; still ignored */
CREATE TABLE IF NOT EXISTS demo (
    id BIGSERIAL PRIMARY KEY,
    note TEXT NOT NULL DEFAULT 'a;b;''c'
);
CREATE OR REPLACE FUNCTION demo_fn() RETURNS void AS $$
BEGIN
    PERFORM 1;
END;
$$ LANGUAGE plpgsql;
`
	stmts := splitSQL(script)
	if len(stmts) != 2 {
		t.Fatalf("expected 2 statements, got %d: %#v", len(stmts), stmts)
	}
}

func TestMigration002SyncAndSplit(t *testing.T) {
	embedded, err := migrationFS.ReadFile("sql/002_authz_schema_audit.sql")
	if err != nil {
		t.Fatalf("read embedded 002: %v", err)
	}
	rootCopy, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", "002_authz_schema_audit.sql"))
	if err != nil {
		t.Fatalf("read migrations/002: %v", err)
	}
	if !bytes.Equal(embedded, rootCopy) {
		t.Fatal("migrations/002_authz_schema_audit.sql differs from internal/store/pg/sql/002_authz_schema_audit.sql")
	}
	stmts := splitSQL(string(embedded))
	if len(stmts) < 10 {
		t.Fatalf("expected multiple DDL statements in 002, got %d", len(stmts))
	}
}
