package syncengine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"syncode/internal/crypto"
	"syncode/internal/db"
	"syncode/internal/gitops"
)

type Reporter struct {
	mu      sync.Mutex
	secrets []string
	logf    func(string)
	prog    func(int)
}

func NewReporter(logf func(string), prog func(int), secrets ...string) *Reporter {
	return &Reporter{secrets: secrets, logf: logf, prog: prog}
}

func (r *Reporter) SetSecrets(secrets ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.secrets = append([]string{}, secrets...)
}

func (r *Reporter) Log(line string) {
	line = gitops.Sanitize(line, r.secrets...)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.logf != nil {
		r.logf(line)
	}
}

func (r *Reporter) Logf(format string, args ...any) {
	r.Log(fmt.Sprintf(format, args...))
}

func (r *Reporter) Progress(pct int) {
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.prog != nil {
		r.prog(pct)
	}
}

type Engine struct {
	Store      *db.Store
	Enc        *crypto.Encrypter
	DataDir    string
	Runner     gitops.Runner
	JobTimeout time.Duration
}

func New(store *db.Store, enc *crypto.Encrypter, dataDir string) *Engine {
	return &Engine{
		Store:      store,
		Enc:        enc,
		DataDir:    dataDir,
		JobTimeout: 30 * time.Minute,
	}
}

func (e *Engine) mirrorDir(repoID int64) string {
	return filepath.Join(e.DataDir, "mirrors", fmt.Sprintf("%d.git", repoID))
}

func (e *Engine) RemoveMirror(repoID int64) error {
	return os.RemoveAll(e.mirrorDir(repoID))
}

func (e *Engine) secretsAndCreds(repo db.Repo) (ghToken, glToken string, ca []byte, err error) {
	ghToken, err = e.Enc.Decrypt(repo.GHTokenEnc)
	if err != nil {
		return "", "", nil, fmt.Errorf("dekripsi token GitHub: %w", err)
	}
	glToken, err = e.Enc.Decrypt(repo.GLTokenEnc)
	if err != nil {
		return "", "", nil, fmt.Errorf("dekripsi token GitLab: %w", err)
	}
	if repo.GLCAEnc != "" {
		caText, err := e.Enc.Decrypt(repo.GLCAEnc)
		if err != nil {
			return "", "", nil, fmt.Errorf("dekripsi CA GitLab: %w", err)
		}
		ca = []byte(caText)
	}
	return ghToken, glToken, ca, nil
}

// SyncRepo menjalankan migrasi satu arah sesuai arah repo (GitHub -> GitLab
// atau GitLab -> GitHub). CA selalu berlaku di sisi GitLab.
func (e *Engine) SyncRepo(ctx context.Context, repo db.Repo, rep *Reporter) error {
	ghToken, glToken, ca, err := e.secretsAndCreds(repo)
	if err != nil {
		return err
	}
	if rep == nil {
		rep = NewReporter(nil, nil)
	}
	rep.SetSecrets(ghToken, glToken)

	srcLabel, dstLabel := "GitHub", "GitLab"
	srcURL, dstURL := repo.GHURL, repo.GLURL
	srcCreds := gitops.Credentials{Token: ghToken}
	dstCreds := gitops.Credentials{Token: glToken, CA: ca}
	if db.NormalizeDirection(repo.Direction) == db.DirectionGLToGH {
		srcLabel, dstLabel = "GitLab", "GitHub"
		srcURL, dstURL = repo.GLURL, repo.GHURL
		srcCreds = gitops.Credentials{Token: glToken, CA: ca}
		dstCreds = gitops.Credentials{Token: ghToken}
	}

	if !e.Runner.AllowLocal {
		if _, err := gitops.NormalizeHTTPSURL(repo.GHURL); err != nil {
			return fmt.Errorf("URL GitHub tidak valid: %w", err)
		}
		if _, err := gitops.NormalizeHTTPSURL(repo.GLURL); err != nil {
			return fmt.Errorf("URL GitLab tidak valid: %w", err)
		}
	}

	rep.Progress(5)
	mirror := e.mirrorDir(repo.ID)
	if _, err := os.Stat(mirror); errors.Is(err, os.ErrNotExist) {
		rep.Logf("Menyiapkan mirror bare di %s", mirror)
		if err := os.MkdirAll(filepath.Dir(mirror), 0o700); err != nil {
			return fmt.Errorf("membuat folder mirror: %w", err)
		}
		if out, err := e.Runner.Run(ctx, "", gitops.Credentials{}, "init", "--bare", mirror); err != nil {
			return fmt.Errorf("git init --bare gagal: %s", commandError(out, err))
		}
	} else if err != nil {
		return fmt.Errorf("memeriksa mirror: %w", err)
	}

	if err := checkContext(ctx); err != nil {
		return err
	}
	rep.Progress(10)
	rep.Logf("Fetch branch dan tag dari %s (prune lokal)...", srcLabel)
	out, err := e.Runner.Run(ctx, mirror, srcCreds,
		"fetch", "--prune", "--no-tags", srcURL,
		"+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*")
	if out != "" {
		rep.Log(strings.TrimRight(out, "\n"))
	}
	if err != nil {
		if cerr := checkContext(ctx); cerr != nil {
			return cerr
		}
		return fmt.Errorf("fetch dari %s gagal: %s", srcLabel, commandError(out, err))
	}

	rep.Progress(35)
	refsOut, err := e.Runner.Run(ctx, mirror, gitops.Credentials{},
		"for-each-ref", "--format=%(refname)", "refs/heads", "refs/tags")
	if err != nil {
		return fmt.Errorf("membaca daftar ref: %s", commandError(refsOut, err))
	}
	var heads, tags []string
	for _, line := range strings.Split(strings.TrimSpace(refsOut), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "refs/heads/"):
			heads = append(heads, line)
		case strings.HasPrefix(line, "refs/tags/"):
			tags = append(tags, line)
		}
	}
	rep.Logf("Ditemukan %d branch dan %d tag.", len(heads), len(tags))
	if len(heads) == 0 && len(tags) == 0 {
		rep.Log("Sumber tidak punya branch atau tag; tidak ada yang di-push.")
		rep.Progress(100)
		return nil
	}

	e.warnLFS(ctx, mirror, heads, rep)

	rep.Progress(55)
	args := []string{"push", "--atomic", dstURL}
	for _, h := range heads {
		rep.Logf("  push %s", h)
		args = append(args, h+":"+h)
	}
	for _, t := range tags {
		rep.Logf("  push %s", t)
		args = append(args, t+":"+t)
	}
	rep.Logf("Push ke %s (atomic, tanpa force, tanpa hapus)...", dstLabel)
	rep.Progress(70)
	pushOut, err := e.Runner.Run(ctx, mirror, dstCreds, args...)
	if pushOut != "" {
		rep.Log(strings.TrimRight(pushOut, "\n"))
	}
	if err != nil {
		if cerr := checkContext(ctx); cerr != nil {
			return cerr
		}
		reason := explainPushFailure(pushOut, dstLabel)
		return fmt.Errorf("%s: %s", reason, commandError(pushOut, err))
	}
	rep.Progress(100)
	rep.Log("Push selesai dan terverifikasi oleh Git.")
	return nil
}

func (e *Engine) warnLFS(ctx context.Context, mirror string, heads []string, rep *Reporter) {
	if len(heads) == 0 {
		return
	}
	if len(heads) > 50 {
		heads = heads[:50]
	}
	args := []string{"grep", "-I", "-l", "-e", "filter=lfs"}
	for _, h := range heads {
		args = append(args, h)
	}
	args = append(args, "--", ".gitattributes", ":(glob)**/.gitattributes")
	out, err := e.Runner.Run(ctx, mirror, gitops.Credentials{}, args...)
	if err == nil && strings.TrimSpace(out) != "" {
		rep.Log("Peringatan: repo tampaknya memakai Git LFS. Versi ini belum menyinkronkan objek LFS.")
	}
}

func checkContext(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("job melewati batas waktu")
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return errors.New("job dibatalkan")
	}
	return nil
}

func commandError(out string, err error) string {
	out = strings.TrimSpace(out)
	if out == "" {
		return err.Error()
	}
	if len(out) > 1200 {
		out = out[:1200] + "..."
	}
	// Ambil baris yang paling informatif saja agar error ringkas.
	lines := strings.Split(out, "\n")
	if len(lines) > 8 {
		lines = lines[len(lines)-8:]
	}
	return fmt.Sprintf("%s (%s)", strings.Join(lines, " | "), err.Error())
}

func containsAny(s string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

func explainPushFailure(out, destLabel string) string {
	low := strings.ToLower(out)
	if destLabel == "GitHub" {
		switch {
		case containsAny(low, "push protection", "secret scanning", "push cannot contain secrets",
			"exposed secret", "secret detected") ||
			(containsAny(low, "gh013", "repository rule") && containsAny(low, "secret", "rahasia")):
			return "Push ditolak GitHub: secret push protection mendeteksi rahasia di commit. Hapus rahasia dari commit/riwayat atau selesaikan bypass di GitHub, lalu sync ulang"
		case containsAny(low, "large files detected", "gh001", "file size limit", "exceeds github",
			"100.00 mb", "100 mb", "too large"):
			return "Push ditolak GitHub: ada file lebih dari 100 MB (batas GitHub). Keluarkan file besar dari riwayat repo lalu sync ulang"
		case strings.Contains(low, "workflow") &&
			containsAny(low, "refusing", "not allowed", "without `workflow`", "without `workflows`",
				"workflow scope", "workflows permission", "permission"):
			return "Push ditolak GitHub: token tidak punya izin Workflows untuk membuat atau memperbarui file di .github/workflows. Tambahkan izin Workflows pada token GitHub"
		case containsAny(low, "repository rule", "gh013"):
			return "Push ditolak oleh aturan repositori (ruleset) GitHub. Periksa pengaturan ruleset/protection di repo GitHub"
		case containsAny(low, "protected", "gh006", "hook declined"):
			return "Push ditolak: branch atau tag dilindungi di GitHub"
		case containsAny(low, "non-fast-forward", "fetch first", "tag already exists", "already exists", "rejected"):
			return "Push ditolak: histori berbeda atau tag berubah di GitHub (tidak memakai force)"
		case containsAny(low, "authentication failed", "could not read username", "could not read password",
			"not authorized", "permission", "403", "401"):
			return "Autentikasi atau izin token GitHub ditolak"
		case containsAny(low, "could not resolve host", "failed to connect", "ssl", "certificate"):
			return "Koneksi atau verifikasi SSL ke GitHub gagal"
		default:
			return "Push ke GitHub gagal"
		}
	}
	switch {
	case containsAny(low, "protected", "not allowed"):
		return "Push ditolak: branch atau tag dilindungi di GitLab"
	case containsAny(low, "non-fast-forward", "fetch first", "tag already exists", "already exists", "rejected"):
		return "Push ditolak: histori berbeda atau tag berubah di GitLab (tidak memakai force)"
	case containsAny(low, "pre-receive hook", "hook declined"):
		return "Push ditolak oleh hook di GitLab"
	case containsAny(low, "authentication failed", "could not read username", "could not read password",
		"not authorized", "permission", "403", "401"):
		return "Autentikasi atau izin token GitLab ditolak"
	case containsAny(low, "could not resolve host", "failed to connect", "ssl", "certificate"):
		return "Koneksi atau verifikasi SSL ke GitLab gagal"
	default:
		return "Push ke GitLab gagal"
	}
}

type ConnResult struct {
	OK      bool
	Summary string
	Error   string
}

func (e *Engine) TestConnection(ctx context.Context, ghURL, ghToken, glURL, glToken string, ca []byte) (ConnResult, ConnResult) {
	if !e.Runner.AllowLocal {
		var err error
		if ghURL, err = gitops.NormalizeHTTPSURL(ghURL); err != nil {
			return ConnResult{Error: "URL GitHub tidak valid: " + err.Error()}, ConnResult{}
		}
		if glURL, err = gitops.NormalizeHTTPSURL(glURL); err != nil {
			return ConnResult{}, ConnResult{Error: "URL GitLab tidak valid: " + err.Error()}
		}
	}
	gh := testOne(ctx, e.Runner, "GitHub", ghURL, gitops.Credentials{Token: ghToken})
	gl := testOne(ctx, e.Runner, "GitLab", glURL, gitops.Credentials{Token: glToken, CA: ca})
	return gh, gl
}

func testOne(ctx context.Context, runner gitops.Runner, label, url string, creds gitops.Credentials) ConnResult {
	if strings.TrimSpace(creds.Token) == "" {
		return ConnResult{Error: "Token kosong"}
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := runner.Run(tctx, "", creds, "ls-remote", "--heads", "--tags", url)
	if err != nil {
		if errors.Is(tctx.Err(), context.DeadlineExceeded) {
			return ConnResult{Error: "Timeout saat menghubungi " + label}
		}
		reason := explainReadFailure(out, label)
		return ConnResult{Error: reason + ": " + commandError(out, err)}
	}
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	if n == 0 {
		return ConnResult{OK: true, Summary: "Akses baca OK (repository kosong)"}
	}
	return ConnResult{OK: true, Summary: fmt.Sprintf("Akses baca OK (%d ref terlihat)", n)}
}

func explainReadFailure(out, label string) string {
	low := strings.ToLower(out)
	switch {
	case containsAny(low, "repository not found", "not found", "404"):
		return "Repository tidak ditemukan atau token tidak punya akses"
	case containsAny(low, "authentication failed", "could not read username", "could not read password",
		"not authorized", "permission", "403", "401"):
		return "Autentikasi atau izin token " + label + " ditolak"
	case containsAny(low, "could not resolve host", "failed to connect", "ssl", "certificate"):
		return "Koneksi atau verifikasi SSL ke " + label + " gagal"
	default:
		return "Gagal mengakses " + label
	}
}
