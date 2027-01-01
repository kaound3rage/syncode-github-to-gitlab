package db

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestMigrationAddsDirectionToLegacyRepos(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dataDir, "syncode.db")
	legacy, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`CREATE TABLE repos (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		gh_url TEXT NOT NULL,
		gh_token_enc TEXT NOT NULL,
		gl_url TEXT NOT NULL,
		gl_token_enc TEXT NOT NULL,
		gl_ca_enc TEXT NOT NULL DEFAULT '',
		schedule TEXT NOT NULL DEFAULT 'off',
		last_sync_at TEXT NOT NULL DEFAULT '',
		last_status TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		updated_at TEXT NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.Exec(`INSERT INTO repos
		(name, gh_url, gh_token_enc, gl_url, gl_token_enc, gl_ca_enc, schedule, created_at, updated_at)
		VALUES ('legacy', 'https://github.com/a/b', 'enc-gh', 'https://gitlab.com/a/b', 'enc-gl', '', 'off',
		'2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := Open(dataDir)
	if err != nil {
		t.Fatalf("Open database lama gagal: %v", err)
	}
	repo, err := store.GetRepo(1)
	if err != nil {
		t.Fatal(err)
	}
	if repo.Direction != DirectionGHToGL {
		t.Fatalf("arah repo lama = %q, mau %q", repo.Direction, DirectionGHToGL)
	}

	id, err := store.CreateRepo(Repo{
		Name:       "gl-source",
		GHURL:      "https://github.com/a/c",
		GHTokenEnc: "enc-gh",
		GLURL:      "https://gitlab.com/a/c",
		GLTokenEnc: "enc-gl",
		Direction:  DirectionGLToGH,
		Schedule:   "off",
	})
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.GetRepo(id)
	if err != nil {
		t.Fatal(err)
	}
	if created.Direction != DirectionGLToGH {
		t.Fatalf("arah repo baru = %q, mau %q", created.Direction, DirectionGLToGH)
	}
	if NormalizeDirection("tidak-dikenal") != DirectionGHToGL {
		t.Fatalf("NormalizeDirection fallback salah: %q", NormalizeDirection("tidak-dikenal"))
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(dataDir)
	if err != nil {
		t.Fatalf("Open ulang setelah migrasi gagal: %v", err)
	}
	defer reopened.Close()
	again, err := reopened.GetRepo(1)
	if err != nil {
		t.Fatal(err)
	}
	if again.Direction != DirectionGHToGL {
		t.Fatalf("arah repo lama setelah open ulang = %q", again.Direction)
	}
}
