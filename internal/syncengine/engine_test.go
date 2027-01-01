package syncengine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"syncode/internal/crypto"
	"syncode/internal/db"
	"syncode/internal/gitops"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v gagal: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func commitFile(t *testing.T, work, name, content string) {
	t.Helper()
	writeFile(t, filepath.Join(work, name), content)
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-m", "update "+name)
}

type fixture struct {
	source string
	dest   string
	work   string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	tmp := t.TempDir()
	work := filepath.Join(tmp, "work")
	source := filepath.Join(tmp, "source.git")
	dest := filepath.Join(tmp, "dest.git")

	runGit(t, tmp, "init", "-b", "main", work)
	writeFile(t, filepath.Join(work, "a.txt"), "awal\n")
	runGit(t, work, "add", ".")
	runGit(t, work, "commit", "-m", "initial")

	runGit(t, work, "checkout", "-b", "feature")
	commitFile(t, work, "feature.txt", "fitur\n")
	runGit(t, work, "checkout", "main")
	runGit(t, work, "tag", "-a", "v1", "-m", "rilis v1")

	runGit(t, tmp, "init", "--bare", source)
	runGit(t, tmp, "init", "--bare", dest)
	runGit(t, work, "push", source, "main", "feature", "--tags")

	return fixture{source: source, dest: dest, work: work}
}

func newTestEngine(t *testing.T) (*Engine, *db.Store) {
	t.Helper()
	dataDir := filepath.Join(t.TempDir(), "data")
	store, err := db.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	enc, err := crypto.NewEncrypter(key)
	if err != nil {
		t.Fatal(err)
	}
	engine := New(store, enc, dataDir)
	engine.Runner = gitops.Runner{AllowLocal: true}
	return engine, store
}

func addRepoWithDirection(t *testing.T, store *db.Store, enc *crypto.Encrypter, ghURL, glURL, direction string) db.Repo {
	t.Helper()
	ghEnc, err := enc.Encrypt("ghp_FAKE_github_token")
	if err != nil {
		t.Fatal(err)
	}
	glEnc, err := enc.Encrypt("glpat-FAKE_gitlab_token")
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.CreateRepo(db.Repo{
		Name:       "fixture",
		GHURL:      ghURL,
		GHTokenEnc: ghEnc,
		GLURL:      glURL,
		GLTokenEnc: glEnc,
		Direction:  direction,
		Schedule:   "off",
	})
	if err != nil {
		t.Fatal(err)
	}
	repo, err := store.GetRepo(id)
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

func addRepo(t *testing.T, store *db.Store, enc *crypto.Encrypter, source, dest string) db.Repo {
	t.Helper()
	return addRepoWithDirection(t, store, enc, source, dest, db.DirectionGHToGL)
}

func refsOf(t *testing.T, bare string) map[string]string {
	t.Helper()
	out := runGit(t, "", "--git-dir", bare, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads", "refs/tags")
	res := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Fields(line)
		if len(parts) == 2 {
			res[parts[0]] = parts[1]
		}
	}
	return res
}

func TestInitialMigrationAndResync(t *testing.T) {
	fx := newFixture(t)
	engine, store := newTestEngine(t)
	repo := addRepo(t, store, engine.Enc, fx.source, fx.dest)

	var logs []string
	rep := NewReporter(func(line string) { logs = append(logs, line) }, nil)
	if err := engine.SyncRepo(context.Background(), repo, rep); err != nil {
		t.Fatalf("migrasi pertama gagal: %v\nlog: %v", err, logs)
	}
	srcRefs := refsOf(t, fx.source)
	destRefs := refsOf(t, fx.dest)
	for _, ref := range []string{"refs/heads/main", "refs/heads/feature", "refs/tags/v1"} {
		if srcRefs[ref] == "" {
			t.Fatalf("fixture source tidak punya %s", ref)
		}
		if destRefs[ref] != srcRefs[ref] {
			t.Fatalf("ref %s tidak sama: source=%s dest=%s", ref, srcRefs[ref], destRefs[ref])
		}
	}
	joined := strings.Join(logs, "\n")
	if strings.Contains(joined, "ghp_FAKE_github_token") || strings.Contains(joined, "glpat-FAKE_gitlab_token") {
		t.Fatalf("token muncul di log")
	}

	commitFile(t, fx.work, "b.txt", "perubahan kedua\n")
	runGit(t, fx.work, "push", fx.source, "main")

	logs = nil
	if err := engine.SyncRepo(context.Background(), repo, rep); err != nil {
		t.Fatalf("sync ulang gagal: %v\nlog: %v", err, logs)
	}
	srcRefs = refsOf(t, fx.source)
	destRefs = refsOf(t, fx.dest)
	if destRefs["refs/heads/main"] != srcRefs["refs/heads/main"] {
		t.Fatalf("sync ulang tidak memperbarui main: dest=%s source=%s", destRefs["refs/heads/main"], srcRefs["refs/heads/main"])
	}
	if destRefs["refs/heads/feature"] != srcRefs["refs/heads/feature"] {
		t.Fatalf("branch feature berubah tidak semestinya")
	}
}

func TestDivergentHistoryFailsWithoutTouchingDestination(t *testing.T) {
	fx := newFixture(t)
	engine, store := newTestEngine(t)
	repo := addRepo(t, store, engine.Enc, fx.source, fx.dest)

	rep := NewReporter(nil, nil)
	if err := engine.SyncRepo(context.Background(), repo, rep); err != nil {
		t.Fatalf("migrasi awal gagal: %v", err)
	}

	destWork := filepath.Join(t.TempDir(), "dest-work")
	runGit(t, "", "clone", "-b", "main", fx.dest, destWork)
	commitFile(t, destWork, "dest.txt", "commit berbeda di tujuan\n")
	runGit(t, destWork, "push", "origin", "main")
	protectedSHA := runGit(t, "", "--git-dir", fx.dest, "rev-parse", "refs/heads/main")

	commitFile(t, fx.work, "src.txt", "commit berbeda di sumber\n")
	runGit(t, fx.work, "push", fx.source, "main")
	sourceSHA := runGit(t, "", "--git-dir", fx.source, "rev-parse", "refs/heads/main")
	if sourceSHA == protectedSHA {
		t.Fatal("fixture divergen tidak terbentuk")
	}

	err := engine.SyncRepo(context.Background(), repo, rep)
	if err == nil {
		t.Fatal("sync seharusnya gagal saat histori berbeda")
	}
	if !strings.Contains(err.Error(), "Push ditolak") {
		t.Fatalf("pesan error tidak menjelaskan penolakan: %v", err)
	}
	afterSHA := runGit(t, "", "--git-dir", fx.dest, "rev-parse", "refs/heads/main")
	if afterSHA != protectedSHA {
		t.Fatalf("tujuan berubah setelah push ditolak: before=%s after=%s", protectedSHA, afterSHA)
	}
}

func TestManagerJobAndStaleRunningOnRestart(t *testing.T) {
	fx := newFixture(t)
	engine, store := newTestEngine(t)
	repo := addRepo(t, store, engine.Enc, fx.source, fx.dest)
	manager := NewManager(engine)
	defer manager.Close()

	jobID, err := manager.Start(repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	var job db.Job
	for {
		job, err = store.GetJob(jobID)
		if err != nil {
			t.Fatal(err)
		}
		if job.Status != "running" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job tidak selesai dalam batas waktu test")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if job.Status != "success" {
		t.Fatalf("status job = %s, err=%s, log=%s", job.Status, job.Error, job.Log)
	}
	if !strings.Contains(job.Log, "Push selesai") {
		t.Fatalf("log job tidak memuat progres: %s", job.Log)
	}
	if strings.Contains(job.Log, "ghp_FAKE_github_token") || strings.Contains(job.Log, "glpat-FAKE_gitlab_token") {
		t.Fatalf("token muncul di log job")
	}
	updatedRepo, err := store.GetRepo(repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updatedRepo.LastStatus != "success" || updatedRepo.LastSyncAt == nil {
		t.Fatalf("status repo tidak diperbarui: %+v", updatedRepo)
	}

	staleID, err := store.CreateJob(repo.ID)
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.MarkStaleJobsFailed()
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("jumlah job stale = %d, mau 1", n)
	}
	stale, err := store.GetJob(staleID)
	if err != nil {
		t.Fatal(err)
	}
	if stale.Status != "failed" || stale.Error == "" {
		t.Fatalf("job stale tidak ditandai gagal: %+v", stale)
	}
}

func TestTokenSanitizedInFailedSyncLog(t *testing.T) {
	fx := newFixture(t)
	engine, store := newTestEngine(t)
	ghEnc, _ := engine.Enc.Encrypt("ghp_SECRET_should_not_leak")
	glEnc, _ := engine.Enc.Encrypt("glpat-SECRET_should_not_leak")
	missing := filepath.Join(t.TempDir(), "ghp_SECRET_should_not_leak", "missing.git")
	id, err := store.CreateRepo(db.Repo{
		Name:       "secret-test",
		GHURL:      missing,
		GHTokenEnc: ghEnc,
		GLURL:      fx.dest,
		GLTokenEnc: glEnc,
		Schedule:   "off",
	})
	if err != nil {
		t.Fatal(err)
	}
	repo, _ := store.GetRepo(id)
	var logs []string
	rep := NewReporter(func(line string) { logs = append(logs, line) }, nil)
	err = engine.SyncRepo(context.Background(), repo, rep)
	if err == nil {
		t.Fatal("sync seharusnya gagal karena source tidak ada")
	}
	joined := strings.Join(logs, "\n") + "\n" + err.Error()
	if strings.Contains(joined, "ghp_SECRET_should_not_leak") {
		t.Fatalf("token bocor ke log/error: %s", joined)
	}
}

func TestInitialMigrationAndResyncGLToGH(t *testing.T) {
	fx := newFixture(t)
	engine, store := newTestEngine(t)
	repo := addRepoWithDirection(t, store, engine.Enc, fx.dest, fx.source, db.DirectionGLToGH)

	var logs []string
	rep := NewReporter(func(line string) { logs = append(logs, line) }, nil)
	if err := engine.SyncRepo(context.Background(), repo, rep); err != nil {
		t.Fatalf("migrasi pertama GitLab -> GitHub gagal: %v\nlog: %v", err, logs)
	}
	srcRefs := refsOf(t, fx.source)
	destRefs := refsOf(t, fx.dest)
	for _, ref := range []string{"refs/heads/main", "refs/heads/feature", "refs/tags/v1"} {
		if dst := destRefs[ref]; dst != srcRefs[ref] {
			t.Fatalf("ref %s tidak sama: source=%s dest=%s", ref, srcRefs[ref], dst)
		}
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "Fetch branch dan tag dari GitLab") || !strings.Contains(joined, "Push ke GitHub") {
		t.Fatalf("log tidak menyebut arah GitLab -> GitHub: %s", joined)
	}
	if strings.Contains(joined, "ghp_FAKE_github_token") || strings.Contains(joined, "glpat-FAKE_gitlab_token") {
		t.Fatalf("token muncul di log")
	}

	commitFile(t, fx.work, "gl-to-gh.txt", "perubahan dari GitLab\n")
	runGit(t, fx.work, "push", fx.source, "main")
	logs = nil
	if err := engine.SyncRepo(context.Background(), repo, rep); err != nil {
		t.Fatalf("sync ulang GitLab -> GitHub gagal: %v\nlog: %v", err, logs)
	}
	srcRefs = refsOf(t, fx.source)
	destRefs = refsOf(t, fx.dest)
	if destRefs["refs/heads/main"] != srcRefs["refs/heads/main"] {
		t.Fatalf("sync ulang tidak memperbarui main: dest=%s source=%s", destRefs["refs/heads/main"], srcRefs["refs/heads/main"])
	}
}

func TestDivergentHistoryGLToGHFailsWithoutTouchingDestination(t *testing.T) {
	fx := newFixture(t)
	engine, store := newTestEngine(t)
	repo := addRepoWithDirection(t, store, engine.Enc, fx.dest, fx.source, db.DirectionGLToGH)

	rep := NewReporter(nil, nil)
	if err := engine.SyncRepo(context.Background(), repo, rep); err != nil {
		t.Fatalf("migrasi awal GitLab -> GitHub gagal: %v", err)
	}

	destWork := filepath.Join(t.TempDir(), "gh-dest-work")
	runGit(t, "", "clone", "-b", "main", fx.dest, destWork)
	commitFile(t, destWork, "dest.txt", "commit berbeda di GitHub\n")
	runGit(t, destWork, "push", "origin", "main")
	protectedSHA := runGit(t, "", "--git-dir", fx.dest, "rev-parse", "refs/heads/main")

	commitFile(t, fx.work, "src.txt", "commit berbeda di GitLab\n")
	runGit(t, fx.work, "push", fx.source, "main")
	if runGit(t, "", "--git-dir", fx.source, "rev-parse", "refs/heads/main") == protectedSHA {
		t.Fatal("fixture divergen tidak terbentuk")
	}

	err := engine.SyncRepo(context.Background(), repo, rep)
	if err == nil {
		t.Fatal("sync GitLab -> GitHub seharusnya gagal saat histori berbeda")
	}
	if !strings.Contains(err.Error(), "Push ditolak") || !strings.Contains(err.Error(), "GitHub") {
		t.Fatalf("pesan error tidak menjelaskan penolakan di GitHub: %v", err)
	}
	if afterSHA := runGit(t, "", "--git-dir", fx.dest, "rev-parse", "refs/heads/main"); afterSHA != protectedSHA {
		t.Fatalf("tujuan GitHub berubah setelah push ditolak: before=%s after=%s", protectedSHA, afterSHA)
	}
}

func TestExplainPushFailureGitHub(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want string
	}{
		{
			name: "file lebih dari 100 MB",
			out:  "remote: error: GH001: Large files detected. File exceeds GitHub's file size limit of 100.00 MB",
			want: "100 MB",
		},
		{
			name: "workflow scope tidak cukup",
			out:  "! [remote rejected] main -> main (refusing to allow a Personal Access Token to create or update workflow `.github/workflows/ci.yml` without `workflow` scope)",
			want: "Workflows",
		},
		{
			name: "secret push protection",
			out:  "remote: error: GH013: Repository rule violations found for refs/heads/main. Push cannot contain secrets",
			want: "push protection",
		},
		{
			name: "ruleset GitHub umum",
			out:  "remote: error: GH013: Repository rule violations found for refs/heads/main",
			want: "ruleset",
		},
		{
			name: "token GitHub ditolak",
			out:  "remote: Permission to org/repo.git denied to user. fatal: Authentication failed for 'https://github.com/org/repo.git/'",
			want: "token GitHub",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := explainPushFailure(tc.out, "GitHub")
			if !strings.Contains(got, tc.want) {
				t.Fatalf("explainPushFailure() = %q, mau memuat %q", got, tc.want)
			}
		})
	}
}
