package gitops

import (
	"strings"
	"testing"
)

func TestNormalizeHTTPSURL(t *testing.T) {
	okCases := map[string]string{
		"https://github.com/acme/app":               "https://github.com/acme/app.git",
		"https://github.com/acme/app.git":           "https://github.com/acme/app.git",
		"https://gitlab.example.com/team/sub/repo/": "https://gitlab.example.com/team/sub/repo.git",
	}
	for in, want := range okCases {
		got, err := NormalizeHTTPSURL(in)
		if err != nil {
			t.Errorf("NormalizeHTTPSURL(%q) error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("NormalizeHTTPSURL(%q) = %q, mau %q", in, got, want)
		}
	}

	badCases := []string{
		"http://github.com/acme/app",
		"git://github.com/acme/app",
		"ssh://git@github.com/acme/app",
		"https://user:pass@github.com/acme/app",
		"https://user@github.com/acme/app",
		"https://github.com/",
		"https://github.com/acme/app?token=abc",
		"https://github.com/acme/app#frag",
		"file:///tmp/repo",
		"/tmp/repo",
		"",
	}
	for _, in := range badCases {
		if got, err := NormalizeHTTPSURL(in); err == nil {
			t.Errorf("NormalizeHTTPSURL(%q) seharusnya ditolak, dapat %q", in, got)
		}
	}
}

func TestSanitizeRemovesTokensAndCredentials(t *testing.T) {
	in := "fatal: https://user:secretpass@github.com/a/b.git token ghp_ABC123 dsn glpat-XYZ"
	out := Sanitize(in, "ghp_ABC123", "glpat-XYZ")
	if strings.Contains(out, "ghp_ABC123") || strings.Contains(out, "glpat-XYZ") {
		t.Fatalf("token masih ada: %s", out)
	}
	if strings.Contains(out, "secretpass") || strings.Contains(out, "user:") {
		t.Fatalf("kredensial URL masih ada: %s", out)
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("tidak ada penanda redaksi: %s", out)
	}
}
