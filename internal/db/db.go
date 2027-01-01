package db

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

const timeLayout = time.RFC3339

type Store struct {
	db *sql.DB
}

func Open(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("membuat data dir: %w", err)
	}
	if err := os.Chmod(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("mengatur izin data dir: %w", err)
	}
	for _, sub := range []string{"mirrors"} {
		p := filepath.Join(dataDir, sub)
		if err := os.MkdirAll(p, 0o700); err != nil {
			return nil, err
		}
	}
	dbPath := filepath.Join(dataDir, "syncode.db")
	dsn := "file:" + dbPath + "?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)" +
		"&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)" +
		"&_pragma=cache_size(-1000)&_pragma=mmap_size(0)"
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	if err := sqlDB.Ping(); err != nil {
		sqlDB.Close()
		return nil, err
	}
	_ = os.Chmod(dbPath, 0o600)
	s := &Store{db: sqlDB}
	if err := s.migrate(); err != nil {
		sqlDB.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS admin (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	password_hash TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
	token_hash TEXT PRIMARY KEY,
	expires_at TEXT NOT NULL,
	created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS repos (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	gh_url TEXT NOT NULL,
	gh_token_enc TEXT NOT NULL,
	gl_url TEXT NOT NULL,
	gl_token_enc TEXT NOT NULL,
	gl_ca_enc TEXT NOT NULL DEFAULT '',
	direction TEXT NOT NULL DEFAULT 'gh_to_gl',
	schedule TEXT NOT NULL DEFAULT 'off',
	last_sync_at TEXT NOT NULL DEFAULT '',
	last_status TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS jobs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	repo_id INTEGER NOT NULL REFERENCES repos(id) ON DELETE CASCADE,
	status TEXT NOT NULL,
	progress INTEGER NOT NULL DEFAULT 0,
	error TEXT NOT NULL DEFAULT '',
	log TEXT NOT NULL DEFAULT '',
	started_at TEXT NOT NULL DEFAULT '',
	finished_at TEXT NOT NULL DEFAULT '',
	duration_ms INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_jobs_repo ON jobs(repo_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_jobs_status ON jobs(status);
`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	return s.ensureDirectionColumn()
}

// ensureDirectionColumn menambahkan kolom direction pada database lama.
// Baris lama otomatis bernilai gh_to_gl (GitHub ke GitLab).
func (s *Store) ensureDirectionColumn() error {
	rows, err := s.db.Query(`PRAGMA table_info(repos)`)
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "direction" {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if found {
		return nil
	}
	_, err = s.db.Exec(`ALTER TABLE repos ADD COLUMN direction TEXT NOT NULL DEFAULT 'gh_to_gl'`)
	return err
}

func nowString() string { return time.Now().UTC().Format(timeLayout) }

func parseTime(s string) *time.Time {
	if s == "" {
		return nil
	}
	t, err := time.Parse(timeLayout, s)
	if err != nil {
		return nil
	}
	return &t
}

// ---- Admin ----

func (s *Store) HasAdmin() (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM admin`).Scan(&n)
	return n > 0, err
}

func (s *Store) GetAdminHash() (string, error) {
	var h string
	err := s.db.QueryRow(`SELECT password_hash FROM admin WHERE id = 1`).Scan(&h)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return h, err
}

func (s *Store) CreateAdmin(passwordHash string) error {
	_, err := s.db.Exec(`INSERT INTO admin (id, password_hash, created_at) VALUES (1, ?, ?)`, passwordHash, nowString())
	return err
}

// ---- Sessions ----

func (s *Store) CreateSession(tokenHash string, expiresAt time.Time) error {
	_, err := s.db.Exec(`INSERT INTO sessions (token_hash, expires_at, created_at) VALUES (?, ?, ?)`,
		tokenHash, expiresAt.UTC().Format(timeLayout), nowString())
	return err
}

func (s *Store) SessionValid(tokenHash string) (bool, error) {
	var expires string
	err := s.db.QueryRow(`SELECT expires_at FROM sessions WHERE token_hash = ?`, tokenHash).Scan(&expires)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	t := parseTime(expires)
	if t == nil || time.Now().UTC().After(*t) {
		_ = s.DeleteSession(tokenHash)
		return false, nil
	}
	return true, nil
}

func (s *Store) DeleteSession(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

func (s *Store) DeleteExpiredSessions() error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at < ?`, nowString())
	return err
}

// ---- Repos ----

const (
	DirectionGHToGL = "gh_to_gl"
	DirectionGLToGH = "gl_to_gh"
)

func NormalizeDirection(v string) string {
	if v == DirectionGLToGH {
		return DirectionGLToGH
	}
	return DirectionGHToGL
}

type Repo struct {
	ID         int64
	Name       string
	GHURL      string
	GHTokenEnc string
	GLURL      string
	GLTokenEnc string
	GLCAEnc    string
	Direction  string
	Schedule   string
	LastSyncAt *time.Time
	LastStatus string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

const repoColumns = `id, name, gh_url, gh_token_enc, gl_url, gl_token_enc, gl_ca_enc, direction, schedule, last_sync_at, last_status, created_at, updated_at`

func scanRepo(scanner interface{ Scan(...any) error }) (Repo, error) {
	var r Repo
	var lastSync, created, updated string
	err := scanner.Scan(&r.ID, &r.Name, &r.GHURL, &r.GHTokenEnc, &r.GLURL, &r.GLTokenEnc,
		&r.GLCAEnc, &r.Direction, &r.Schedule, &lastSync, &r.LastStatus, &created, &updated)
	if err != nil {
		return Repo{}, err
	}
	r.Direction = NormalizeDirection(r.Direction)
	r.LastSyncAt = parseTime(lastSync)
	if t := parseTime(created); t != nil {
		r.CreatedAt = *t
	}
	if t := parseTime(updated); t != nil {
		r.UpdatedAt = *t
	}
	return r, nil
}

func (s *Store) ListRepos() ([]Repo, error) {
	rows, err := s.db.Query(`SELECT ` + repoColumns + ` FROM repos ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Repo
	for rows.Next() {
		r, err := scanRepo(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetRepo(id int64) (Repo, error) {
	r, err := scanRepo(s.db.QueryRow(`SELECT `+repoColumns+` FROM repos WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Repo{}, ErrNotFound
	}
	return r, err
}

var ErrNotFound = errors.New("not found")

func (s *Store) CreateRepo(r Repo) (int64, error) {
	now := nowString()
	res, err := s.db.Exec(`INSERT INTO repos
		(name, gh_url, gh_token_enc, gl_url, gl_token_enc, gl_ca_enc, direction, schedule, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.Name, r.GHURL, r.GHTokenEnc, r.GLURL, r.GLTokenEnc, r.GLCAEnc, NormalizeDirection(r.Direction), r.Schedule, now, now)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) UpdateRepo(r Repo) error {
	_, err := s.db.Exec(`UPDATE repos SET
		name = ?, gh_url = ?, gh_token_enc = ?, gl_url = ?, gl_token_enc = ?, gl_ca_enc = ?, direction = ?, schedule = ?, updated_at = ?
		WHERE id = ?`,
		r.Name, r.GHURL, r.GHTokenEnc, r.GLURL, r.GLTokenEnc, r.GLCAEnc, NormalizeDirection(r.Direction), r.Schedule, nowString(), r.ID)
	return err
}

func (s *Store) DeleteRepo(id int64) error {
	_, err := s.db.Exec(`DELETE FROM repos WHERE id = ?`, id)
	return err
}

func (s *Store) UpdateRepoSync(id int64, status string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE repos SET last_sync_at = ?, last_status = ? WHERE id = ?`,
		at.UTC().Format(timeLayout), status, id)
	return err
}

// ---- Jobs ----

type Job struct {
	ID         int64
	RepoID     int64
	Status     string
	Progress   int
	Error      string
	Log        string
	StartedAt  *time.Time
	FinishedAt *time.Time
	DurationMs int64
	CreatedAt  time.Time
}

const jobColumns = `id, repo_id, status, progress, error, log, started_at, finished_at, duration_ms, created_at`

func scanJob(scanner interface{ Scan(...any) error }) (Job, error) {
	var j Job
	var started, finished, created string
	err := scanner.Scan(&j.ID, &j.RepoID, &j.Status, &j.Progress, &j.Error, &j.Log,
		&started, &finished, &j.DurationMs, &created)
	if err != nil {
		return Job{}, err
	}
	j.StartedAt = parseTime(started)
	j.FinishedAt = parseTime(finished)
	if t := parseTime(created); t != nil {
		j.CreatedAt = *t
	}
	return j, nil
}

func (s *Store) CreateJob(repoID int64) (int64, error) {
	now := nowString()
	res, err := s.db.Exec(`INSERT INTO jobs (repo_id, status, progress, started_at, created_at)
		VALUES (?, 'running', 0, ?, ?)`, repoID, now, now)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) UpdateJobProgress(id int64, progress int) error {
	_, err := s.db.Exec(`UPDATE jobs SET progress = ? WHERE id = ?`, progress, id)
	return err
}

func (s *Store) AppendJobLog(id int64, chunk string) error {
	_, err := s.db.Exec(`UPDATE jobs SET log = log || ? WHERE id = ?`, chunk, id)
	return err
}

func (s *Store) FinishJob(id int64, status, errMsg string, progress int, duration time.Duration) error {
	now := nowString()
	_, err := s.db.Exec(`UPDATE jobs SET status = ?, error = ?, progress = ?, finished_at = ?, duration_ms = ? WHERE id = ?`,
		status, errMsg, progress, now, duration.Milliseconds(), id)
	return err
}

func (s *Store) GetJob(id int64) (Job, error) {
	j, err := scanJob(s.db.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	return j, err
}

func (s *Store) ListJobsByRepo(repoID int64, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.db.Query(`SELECT `+jobColumns+` FROM jobs WHERE repo_id = ? ORDER BY id DESC LIMIT ?`, repoID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *Store) LatestJobByRepo(repoID int64) (Job, error) {
	j, err := scanJob(s.db.QueryRow(`SELECT `+jobColumns+` FROM jobs WHERE repo_id = ? ORDER BY id DESC LIMIT 1`, repoID))
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrNotFound
	}
	return j, err
}

func (s *Store) MarkStaleJobsFailed() (int64, error) {
	now := nowString()
	res, err := s.db.Exec(`UPDATE jobs SET status = 'failed', error = 'Aplikasi restart saat job berjalan', finished_at = ?
		WHERE status IN ('running', 'pending')`, now)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		_, _ = s.db.Exec(`UPDATE repos SET last_status = 'failed', last_sync_at = ?
			WHERE id IN (SELECT DISTINCT repo_id FROM jobs WHERE status = 'failed' AND finished_at = ?)`, now, now)
	}
	return n, nil
}
