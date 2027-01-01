package gitops

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// NormalizeHTTPSURL memvalidasi dan menormalkan URL remote.
// Hanya https://, tanpa kredensial di URL, dan selalu berakhiran .git.
func NormalizeHTTPSURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("URL wajib diisi")
	}
	if strings.ContainsAny(raw, "\r\n\t ") {
		return "", errors.New("URL tidak boleh mengandung spasi atau baris baru")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("format URL tidak valid")
	}
	if strings.ToLower(u.Scheme) != "https" {
		return "", errors.New("hanya URL https:// yang didukung")
	}
	if u.User != nil {
		return "", errors.New("URL tidak boleh berisi username atau password")
	}
	if u.Host == "" || u.Hostname() == "" {
		return "", errors.New("host URL wajib diisi")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("URL tidak boleh berisi query atau fragment")
	}
	u.Scheme = "https"
	p := strings.TrimRight(u.Path, "/")
	if p == "" || p == "/" {
		return "", errors.New("path repository pada URL wajib diisi")
	}
	if !strings.HasSuffix(p, ".git") {
		p += ".git"
	}
	u.Path = p
	return u.String(), nil
}

// Sanitize menghapus token dan kredensial URL dari teks output Git.
func Sanitize(s string, secrets ...string) string {
	for _, sec := range secrets {
		if sec == "" {
			continue
		}
		s = strings.ReplaceAll(s, sec, "[REDACTED]")
	}
	return credURLRe.ReplaceAllString(s, "$1[REDACTED]@")
}

var credURLRe = regexp.MustCompile(`(?i)(https?://)[^/\s:@]+(?::[^/\s@]*)?@`)

type Credentials struct {
	Token string
	CA    []byte
}

type Runner struct {
	// AllowLocal hanya untuk test internal yang memakai repo Git lokal.
	AllowLocal bool
}

type runResult struct {
	output string
	err    error
}

func (r Runner) Run(ctx context.Context, dir string, creds Credentials, args ...string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("menentukan path executable: %w", err)
	}
	tmp, err := os.MkdirTemp("", "syncode-git-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	_ = os.Chmod(tmp, 0o700)

	gitArgs := []string{
		"-c", "credential.helper=",
		"-c", "http.followRedirects=false",
		"-c", "http.sslVerify=true",
	}
	if !r.AllowLocal {
		gitArgs = append(gitArgs, "-c", "protocol.file.allow=never")
	}
	if len(creds.CA) > 0 {
		caPath := filepath.Join(tmp, "ca.pem")
		if err := os.WriteFile(caPath, creds.CA, 0o600); err != nil {
			return "", err
		}
		gitArgs = append(gitArgs, "-c", "http.sslCAInfo="+caPath)
	}
	gitArgs = append(gitArgs, args...)

	cmd := exec.CommandContext(ctx, "git", gitArgs...)
	if dir != "" {
		cmd.Dir = dir
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + tmp,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_ASKPASS=" + exe,
		"SYNCODE_ASKPASS=1",
		"SYNCODE_ASKPASS_USER=oauth2",
		"SYNCODE_ASKPASS_TOKEN=" + creds.Token,
	}
	if !r.AllowLocal {
		env = append(env, "GIT_ALLOW_PROTOCOL=https")
	}
	cmd.Env = env

	out, err := cmd.CombinedOutput()
	sanitized := Sanitize(string(out), creds.Token)
	if err != nil {
		return sanitized, fmt.Errorf("git %s: %w", args[0], err)
	}
	return sanitized, nil
}

// Askpass dipanggil oleh git lewat GIT_ASKPASS; token dibaca dari environment.
func Askpass(args []string) int {
	prompt := ""
	if len(args) > 1 {
		prompt = strings.ToLower(strings.Join(args[1:], " "))
	}
	switch {
	case strings.Contains(prompt, "username"):
		fmt.Println(os.Getenv("SYNCODE_ASKPASS_USER"))
	case strings.Contains(prompt, "password"), strings.Contains(prompt, "passphrase"), prompt == "":
		fmt.Println(os.Getenv("SYNCODE_ASKPASS_TOKEN"))
	default:
		fmt.Println(os.Getenv("SYNCODE_ASKPASS_TOKEN"))
	}
	return 0
}

func IsLocalAllowedPath(raw string) bool {
	if strings.HasPrefix(raw, "file://") {
		return true
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") {
		return true
	}
	return false
}
