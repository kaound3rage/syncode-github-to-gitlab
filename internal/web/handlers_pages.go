package web

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"syncode/internal/db"
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func parseIDValue(s string) (int64, error) {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, errors.New("id tidak valid")
	}
	return n, nil
}

type repoView struct {
	Repo         db.Repo
	Running      bool
	RunningJobID int64
}

type dashboardData struct {
	Base
	Repos     []repoView
	Count     int
	Scheduled int
}

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request) {
	repos, err := s.Store.ListRepos()
	if err != nil {
		slog.Error("list repos", "err", err)
		s.renderError(w, r, http.StatusInternalServerError, "Gagal membaca daftar repo")
		return
	}
	views := make([]repoView, 0, len(repos))
	scheduled := 0
	for _, repo := range repos {
		v := repoView{Repo: repo}
		if jobID, ok := s.Manager.ActiveJobID(repo.ID); ok {
			v.Running = true
			v.RunningJobID = jobID
		}
		if repo.Schedule != "" && repo.Schedule != "off" {
			scheduled++
		}
		views = append(views, v)
	}
	s.render(w, r, "dashboard", dashboardData{
		Base:      s.base(r, "Repositori"),
		Repos:     views,
		Count:     len(views),
		Scheduled: scheduled,
	}, http.StatusOK)
}

type repoDetailData struct {
	Base
	Repo         db.Repo
	Jobs         []db.Job
	Running      bool
	RunningJobID int64
	HasCA        bool
}

func (s *Server) handleRepoDetail(w http.ResponseWriter, r *http.Request) {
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
		s.renderError(w, r, http.StatusInternalServerError, "Gagal membaca repo")
		return
	}
	jobs, err := s.Store.ListJobsByRepo(id, 50)
	if err != nil {
		s.renderError(w, r, http.StatusInternalServerError, "Gagal membaca riwayat job")
		return
	}
	data := repoDetailData{
		Base:  s.base(r, repo.Name),
		Repo:  repo,
		Jobs:  jobs,
		HasCA: repo.GLCAEnc != "",
	}
	if jobID, ok := s.Manager.ActiveJobID(id); ok {
		data.Running = true
		data.RunningJobID = jobID
	}
	s.render(w, r, "repo_detail", data, http.StatusOK)
}

type jobData struct {
	Base
	Job     db.Job
	Repo    db.Repo
	Running bool
}

func (s *Server) handleJob(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		s.renderError(w, r, http.StatusNotFound, "Job tidak ditemukan")
		return
	}
	job, err := s.Store.GetJob(id)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			s.renderError(w, r, http.StatusNotFound, "Job tidak ditemukan")
			return
		}
		s.renderError(w, r, http.StatusInternalServerError, "Gagal membaca job")
		return
	}
	repo, err := s.Store.GetRepo(job.RepoID)
	if err != nil {
		if errors.Is(err, db.ErrNotFound) {
			s.renderError(w, r, http.StatusNotFound, "Repo sudah dihapus")
			return
		}
		s.renderError(w, r, http.StatusInternalServerError, "Gagal membaca repo")
		return
	}
	s.render(w, r, "job", jobData{
		Base:    s.base(r, "Job #"+itoa(job.ID)),
		Job:     job,
		Repo:    repo,
		Running: job.Status == "running",
	}, http.StatusOK)
}

func (s *Server) handleJobLive(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	job, err := s.Store.GetJob(id)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	repo, _ := s.Store.GetRepo(job.RepoID)
	s.renderFragment(w, r, "jobs_live", jobData{
		Base:    s.base(r, ""),
		Job:     job,
		Repo:    repo,
		Running: job.Status == "running",
	})
}

func (s *Server) handleJobCancel(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r)
	if err != nil {
		s.renderError(w, r, http.StatusNotFound, "Job tidak ditemukan")
		return
	}
	if _, err := s.Store.GetJob(id); err != nil {
		s.renderError(w, r, http.StatusNotFound, "Job tidak ditemukan")
		return
	}
	s.Manager.CancelJob(id)
	http.Redirect(w, r, "/jobs/"+itoa(id), http.StatusSeeOther)
}
