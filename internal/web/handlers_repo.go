package web

import (
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"syncode/internal/db"
	"syncode/internal/gitops"
	"syncode/internal/syncengine"
)

type repoFormValues struct {
	Name      string
	Direction string
	GHURL     string
	GLURL     string
	Schedule  string
}

type repoFormData struct {
	Base
	IsEdit bool
	RepoID int64
	Values repoFormValues
	HasCA  bool
	Error  string
}

type testResultData struct {
	SourceLabel string
	DestLabel   string
	Source      syncengine.ConnResult
	Dest        syncengine.ConnResult
}

func newTestResult(direction string, gh, gl syncengine.ConnResult) testResultData {
	if db.NormalizeDirection(direction) == db.DirectionGLToGH {
		return testResultData{
			SourceLabel: "GitLab",
			DestLabel:   "GitHub",
			Source:      gl,
			Dest:        gh,
		}
	}
	return testResultData{
		SourceLabel: "GitHub",
		DestLabel:   "GitLab",
		Source:      gh,
		Dest:        gl,
	}
}

func validSchedule(v string) string {
	switch v {
	case "off", "1h", "6h", "24h":
		return v
	default:
		return "off"
	}
}

func readCAFile(r *http.Request) (data []byte, present bool, err error) {
	file, hdr, err := r.FormFile("gl_ca")
	if errors.Is(err, http.ErrMissingFile) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, errors.New("gagal membaca file CA")
	}
	defer file.Close()
	if hdr.Size > 1<<20 {
		return nil, true, errors.New("file CA terlalu besar (maksimal 1 MB)")
	}
	raw, err := io.ReadAll(io.LimitReader(file, 1<<20+1))
	if err != nil || len(raw) == 0 {
		return nil, true, errors.New("file CA kosong atau tidak terbaca")
	}
	if len(raw) > 1<<20 {
		return nil, true, errors.New("file CA terlalu besar (maksimal 1 MB)")
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(raw) {
		return nil, true, errors.New("file CA bukan sertifikat PEM yang valid")
	}
	return raw, true, nil
}

func (s *Server) handleRepoNew(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, "repo_form", repoFormData{
		Base:   s.base(r, "Tambah Repo"),
		Values: repoFormValues{Direction: db.DirectionGHToGL, Schedule: "off"},
	}, http.StatusOK)
}

func (s *Server) parseRepoCore(r *http.Request) (repoFormValues, error) {
	vals := repoFormValues{
		Name:      strings.TrimSpace(r.FormValue("name")),
		Direction: db.NormalizeDirection(strings.TrimSpace(r.FormValue("direction"))),
		GHURL:     strings.TrimSpace(r.FormValue("gh_url")),
		GLURL:     strings.TrimSpace(r.FormValue("gl_url")),
		Schedule:  validSchedule(r.FormValue("schedule")),
	}
	if vals.Name == "" {
		return vals, errors.New("Nama repo wajib diisi.")
	}
	if len(vals.Name) > 100 {
		return vals, errors.New("Nama repo maksimal 100 karakter.")
	}
	gh, err := gitops.NormalizeHTTPSURL(vals.GHURL)
	if err != nil {
		return vals, errors.New("URL GitHub: " + err.Error())
	}
	gl, err := gitops.NormalizeHTTPSURL(vals.GLURL)
	if err != nil {
		return vals, errors.New("URL GitLab: " + err.Error())
	}
	vals.GHURL, vals.GLURL = gh, gl
	return vals, nil
}

func (s *Server) handleRepoCreate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(2 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		s.renderError(w, r, http.StatusBadRequest, "Form tidak valid")
		return
	}
	vals, err := s.parseRepoCore(r)
	if err == nil {
		ghToken := strings.TrimSpace(r.FormValue("gh_token"))
		glToken := strings.TrimSpace(r.FormValue("gl_token"))
		if ghToken == "" {
			err = errors.New("Token GitHub wajib diisi.")
		} else if glToken == "" {
			err = errors.New("Token GitLab wajib diisi.")
		}
		if err == nil {
			ca, hasCA, caErr := readCAFile(r)
			if caErr != nil {
				err = caErr
			} else {
				ghEnc, encErr := s.Enc.Encrypt(ghToken)
				if encErr != nil {
					err = errors.New("Gagal mengenkripsi token GitHub.")
				} else {
					glEnc, encErr := s.Enc.Encrypt(glToken)
					if encErr != nil {
						err = errors.New("Gagal mengenkripsi token GitLab.")
					} else {
						caEnc := ""
						if hasCA && len(ca) > 0 {
							caEnc, encErr = s.Enc.Encrypt(string(ca))
							if encErr != nil {
								err = errors.New("Gagal mengenkripsi file CA.")
							}
						}
						if err == nil {
							id, createErr := s.Store.CreateRepo(db.Repo{
								Name:       vals.Name,
								GHURL:      vals.GHURL,
								GHTokenEnc: ghEnc,
								GLURL:      vals.GLURL,
								GLTokenEnc: glEnc,
								GLCAEnc:    caEnc,
								Direction:  vals.Direction,
								Schedule:   vals.Schedule,
							})
							if createErr != nil {
								slog.Error("create repo", "err", createErr)
								err = errors.New("Gagal menyimpan repo.")
							} else {
								slog.Info("repo ditambahkan", "repo_id", id, "name", vals.Name)
								http.Redirect(w, r, "/repos/"+itoa(id), http.StatusSeeOther)
								return
							}
						}
					}
				}
			}
		}
	}
	s.render(w, r, "repo_form", repoFormData{
		Base:   s.base(r, "Tambah Repo"),
		Values: vals,
		Error:  err.Error(),
	}, http.StatusBadRequest)
}

func (s *Server) handleRepoEdit(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		s.renderError(w, r, http.StatusNotFound, "Repo tidak ditemukan")
		return
	}
	repo, err := s.Store.GetRepo(id)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			s.renderError(w, r, http.StatusNotFound, "Repo tidak ditemukan")
			return
		}
		s.renderError(w, r, http.StatusInternalServerError, "Gagal membaca data repo")
		return
	}
	s.render(w, r, "repo_form", repoFormData{
		Base:   s.base(r, "Ubah Repo"),
		IsEdit: true,
		RepoID: repo.ID,
		Values: repoFormValues{
			Name:      repo.Name,
			Direction: repo.Direction,
			GHURL:     repo.GHURL,
			GLURL:     repo.GLURL,
			Schedule:  repo.Schedule,
		},
		HasCA: repo.GLCAEnc != "",
	}, http.StatusOK)
}

func (s *Server) handleRepoUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		s.renderError(w, r, http.StatusNotFound, "Repo tidak ditemukan")
		return
	}
	existing, err := s.Store.GetRepo(id)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			s.renderError(w, r, http.StatusNotFound, "Repo tidak ditemukan")
			return
		}
		s.renderError(w, r, http.StatusInternalServerError, "Gagal membaca data repo")
		return
	}
	if err := r.ParseMultipartForm(2 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		s.renderError(w, r, http.StatusBadRequest, "Form tidak valid")
		return
	}
	vals, err := s.parseRepoCore(r)
	updated := existing
	updated.Name = vals.Name
	updated.Direction = vals.Direction
	updated.GHURL = vals.GHURL
	updated.GLURL = vals.GLURL
	updated.Schedule = vals.Schedule
	directionChanged := db.NormalizeDirection(existing.Direction) != db.NormalizeDirection(vals.Direction)
	if err == nil && directionChanged {
		if _, running := s.Manager.ActiveJobID(id); running {
			err = errors.New("Tunggu job yang sedang berjalan selesai sebelum mengubah arah sync.")
		}
	}

	if err == nil {
		ghToken := strings.TrimSpace(r.FormValue("gh_token"))
		if ghToken != "" {
			updated.GHTokenEnc, err = s.Enc.Encrypt(ghToken)
			if err != nil {
				err = errors.New("Gagal mengenkripsi token GitHub.")
			}
		}
	}
	if err == nil {
		glToken := strings.TrimSpace(r.FormValue("gl_token"))
		if glToken != "" {
			updated.GLTokenEnc, err = s.Enc.Encrypt(glToken)
			if err != nil {
				err = errors.New("Gagal mengenkripsi token GitLab.")
			}
		}
	}
	if err == nil {
		ca, hasCA, caErr := readCAFile(r)
		if caErr != nil {
			err = caErr
		} else if r.FormValue("remove_ca") == "1" {
			updated.GLCAEnc = ""
		} else if hasCA && len(ca) > 0 {
			updated.GLCAEnc, err = s.Enc.Encrypt(string(ca))
			if err != nil {
				err = errors.New("Gagal mengenkripsi file CA.")
			}
		}
	}
	if err == nil {
		if updateErr := s.Store.UpdateRepo(updated); updateErr != nil {
			slog.Error("update repo", "err", updateErr)
			err = errors.New("Gagal menyimpan perubahan repo.")
		} else {
			if directionChanged {
				if mirrorErr := s.Engine.RemoveMirror(id); mirrorErr != nil {
					slog.Warn("hapus mirror setelah ubah arah", "repo_id", id, "err", mirrorErr)
				}
			}
			slog.Info("repo diubah", "repo_id", id, "direction", updated.Direction)
			http.Redirect(w, r, "/repos/"+itoa(id), http.StatusSeeOther)
			return
		}
	}
	s.render(w, r, "repo_form", repoFormData{
		Base:   s.base(r, "Ubah Repo"),
		IsEdit: true,
		RepoID: existing.ID,
		Values: vals,
		HasCA:  updated.GLCAEnc != "",
		Error:  err.Error(),
	}, http.StatusBadRequest)
}

func (s *Server) handleRepoDelete(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		s.renderError(w, r, http.StatusNotFound, "Repo tidak ditemukan")
		return
	}
	if jobID, running := s.Manager.ActiveJobID(id); running {
		s.Manager.CancelJob(jobID)
	}
	if err := s.Store.DeleteRepo(id); err != nil {
		slog.Error("delete repo", "err", err)
		s.renderError(w, r, http.StatusInternalServerError, "Gagal menghapus repo")
		return
	}
	if err := s.Engine.RemoveMirror(id); err != nil {
		slog.Warn("hapus mirror", "repo_id", id, "err", err)
	}
	slog.Info("repo dihapus", "repo_id", id)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *Server) handleRepoSync(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		s.renderError(w, r, http.StatusNotFound, "Repo tidak ditemukan")
		return
	}
	jobID, err := s.Manager.Start(id)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			s.renderError(w, r, http.StatusNotFound, "Repo tidak ditemukan")
			return
		}
		slog.Error("start job", "repo_id", id, "err", err)
		s.renderError(w, r, http.StatusInternalServerError, "Gagal memulai job")
		return
	}
	http.Redirect(w, r, "/jobs/"+itoa(jobID), http.StatusSeeOther)
}

func (s *Server) handleRepoTestStored(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		s.renderError(w, r, http.StatusNotFound, "Repo tidak ditemukan")
		return
	}
	repo, err := s.Store.GetRepo(id)
	if err != nil {
		s.renderError(w, r, http.StatusNotFound, "Repo tidak ditemukan")
		return
	}
	ghToken, glToken, ca, err := s.decryptRepoCreds(repo)
	if err != nil {
		sanitized := "Kredensial tersimpan tidak bisa didekripsi. Periksa SYNCODE_SECRET_KEY."
		s.renderFragment(w, r, "test_result", newTestResult(repo.Direction,
			syncengine.ConnResult{Error: sanitized}, syncengine.ConnResult{Error: sanitized}))
		return
	}
	gh, gl := s.Engine.TestConnection(r.Context(), repo.GHURL, ghToken, repo.GLURL, glToken, ca)
	gh.Summary = gitops.Sanitize(gh.Summary, ghToken, glToken)
	gh.Error = gitops.Sanitize(gh.Error, ghToken, glToken)
	gl.Summary = gitops.Sanitize(gl.Summary, ghToken, glToken)
	gl.Error = gitops.Sanitize(gl.Error, ghToken, glToken)
	s.renderFragment(w, r, "test_result", newTestResult(repo.Direction, gh, gl))
}

func (s *Server) handleRepoTestForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseMultipartForm(2 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
		s.renderError(w, r, http.StatusBadRequest, "Form tidak valid")
		return
	}
	var stored *db.Repo
	if idStr := strings.TrimSpace(r.FormValue("repo_id")); idStr != "" {
		if id, err := parseIDValue(idStr); err == nil {
			if repo, err := s.Store.GetRepo(id); err == nil {
				stored = &repo
			}
		}
	}
	direction := db.DirectionGHToGL
	if stored != nil {
		direction = db.NormalizeDirection(stored.Direction)
	}
	if rawDirection := strings.TrimSpace(r.FormValue("direction")); rawDirection != "" {
		direction = db.NormalizeDirection(rawDirection)
	}

	ghURL := strings.TrimSpace(r.FormValue("gh_url"))
	glURL := strings.TrimSpace(r.FormValue("gl_url"))
	ghToken := strings.TrimSpace(r.FormValue("gh_token"))
	glToken := strings.TrimSpace(r.FormValue("gl_token"))
	var ca []byte

	if stored != nil {
		if ghURL == "" {
			ghURL = stored.GHURL
		}
		if glURL == "" {
			glURL = stored.GLURL
		}
		if r.FormValue("remove_ca") != "1" || ghToken == "" || glToken == "" {
			if stGH, stGL, stCA, err := s.decryptRepoCreds(*stored); err == nil {
				if ghToken == "" {
					ghToken = stGH
				}
				if glToken == "" {
					glToken = stGL
				}
				if r.FormValue("remove_ca") != "1" {
					ca = stCA
				}
			}
		}
	}
	if uploaded, present, err := readCAFile(r); err != nil {
		res := syncengine.ConnResult{Error: err.Error()}
		s.renderFragment(w, r, "test_result", newTestResult(direction, res, res))
		return
	} else if present && len(uploaded) > 0 {
		ca = uploaded
	}

	normGH, ghErr := gitops.NormalizeHTTPSURL(ghURL)
	normGL, glErr := gitops.NormalizeHTTPSURL(glURL)
	var ghRes, glRes syncengine.ConnResult
	if ghErr != nil {
		ghRes = syncengine.ConnResult{Error: "URL GitHub tidak valid: " + ghErr.Error()}
	} else if ghToken == "" {
		ghRes = syncengine.ConnResult{Error: "Token GitHub kosong."}
	}
	if glErr != nil {
		glRes = syncengine.ConnResult{Error: "URL GitLab tidak valid: " + glErr.Error()}
	} else if glToken == "" {
		glRes = syncengine.ConnResult{Error: "Token GitLab kosong."}
	}
	if ghErr != nil || glErr != nil || ghToken == "" || glToken == "" {
		s.renderFragment(w, r, "test_result", newTestResult(direction, ghRes, glRes))
		return
	}
	gh, gl := s.Engine.TestConnection(r.Context(), normGH, ghToken, normGL, glToken, ca)
	gh.Summary = gitops.Sanitize(gh.Summary, ghToken, glToken)
	gh.Error = gitops.Sanitize(gh.Error, ghToken, glToken)
	gl.Summary = gitops.Sanitize(gl.Summary, ghToken, glToken)
	gl.Error = gitops.Sanitize(gl.Error, ghToken, glToken)
	s.renderFragment(w, r, "test_result", newTestResult(direction, gh, gl))
}

func (s *Server) decryptRepoCreds(repo db.Repo) (ghToken, glToken string, ca []byte, err error) {
	ghToken, err = s.Enc.Decrypt(repo.GHTokenEnc)
	if err != nil {
		return "", "", nil, err
	}
	glToken, err = s.Enc.Decrypt(repo.GLTokenEnc)
	if err != nil {
		return "", "", nil, err
	}
	if repo.GLCAEnc != "" {
		text, err := s.Enc.Decrypt(repo.GLCAEnc)
		if err != nil {
			return "", "", nil, err
		}
		ca = []byte(text)
	}
	return ghToken, glToken, ca, nil
}
