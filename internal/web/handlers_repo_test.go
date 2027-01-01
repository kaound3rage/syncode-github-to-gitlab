package web

import (
	"testing"

	"syncode/internal/db"
	"syncode/internal/syncengine"
)

func TestNewTestResultFollowsDirection(t *testing.T) {
	gh := syncengine.ConnResult{OK: true, Summary: "gh"}
	gl := syncengine.ConnResult{OK: true, Summary: "gl"}

	ghToGL := newTestResult(db.DirectionGHToGL, gh, gl)
	if ghToGL.SourceLabel != "GitHub" || ghToGL.DestLabel != "GitLab" || ghToGL.Source.Summary != "gh" || ghToGL.Dest.Summary != "gl" {
		t.Fatalf("hasil tes gh_to_gl salah: %+v", ghToGL)
	}
	glToGH := newTestResult(db.DirectionGLToGH, gh, gl)
	if glToGH.SourceLabel != "GitLab" || glToGH.DestLabel != "GitHub" || glToGH.Source.Summary != "gl" || glToGH.Dest.Summary != "gh" {
		t.Fatalf("hasil tes gl_to_gh salah: %+v", glToGH)
	}
}
