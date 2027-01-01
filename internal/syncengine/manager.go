package syncengine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"syncode/internal/db"
)

type activeJob struct {
	jobID    int64
	cancel   context.CancelFunc
	canceled atomic.Bool
}

type Manager struct {
	Engine *Engine
	ropts  sync.RWMutex
	active map[int64]*activeJob // key: repoID

	rootCtx    context.Context
	rootCancel context.CancelFunc
}

func NewManager(engine *Engine) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{
		Engine:     engine,
		active:     make(map[int64]*activeJob),
		rootCtx:    ctx,
		rootCancel: cancel,
	}
}

func (m *Manager) Close() {
	m.rootCancel()
	m.ropts.Lock()
	for _, a := range m.active {
		a.cancel()
	}
	m.ropts.Unlock()
}

func (m *Manager) ActiveJobID(repoID int64) (int64, bool) {
	m.ropts.RLock()
	defer m.ropts.RUnlock()
	a, ok := m.active[repoID]
	if !ok {
		return 0, false
	}
	return a.jobID, true
}

func (m *Manager) CancelJob(jobID int64) bool {
	m.ropts.Lock()
	defer m.ropts.Unlock()
	for _, a := range m.active {
		if a.jobID == jobID {
			a.canceled.Store(true)
			a.cancel()
			return true
		}
	}
	return false
}

func (m *Manager) Start(repoID int64) (int64, error) {
	m.ropts.RLock()
	if a, ok := m.active[repoID]; ok {
		m.ropts.RUnlock()
		return a.jobID, nil
	}
	m.ropts.RUnlock()

	repo, err := m.Engine.Store.GetRepo(repoID)
	if err != nil {
		return 0, err
	}

	m.ropts.Lock()
	if a, ok := m.active[repoID]; ok {
		m.ropts.Unlock()
		return a.jobID, nil
	}
	jobID, err := m.Engine.Store.CreateJob(repoID)
	if err != nil {
		m.ropts.Unlock()
		return 0, err
	}
	timeout := m.Engine.JobTimeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	ctx, cancel := context.WithTimeout(m.rootCtx, timeout)
	a := &activeJob{jobID: jobID, cancel: cancel}
	m.active[repoID] = a
	m.ropts.Unlock()

	go m.runJob(ctx, cancel, repo, jobID, a)
	return jobID, nil
}

func (m *Manager) runJob(ctx context.Context, cancel context.CancelFunc, repo db.Repo, jobID int64, a *activeJob) {
	defer func() {
		cancel()
		m.ropts.Lock()
		if cur, ok := m.active[repo.ID]; ok && cur.jobID == jobID {
			delete(m.active, repo.ID)
		}
		m.ropts.Unlock()
	}()

	start := time.Now()
	var progress atomic.Int32
	store := m.Engine.Store

	appendLine := func(line string) {
		stamp := time.Now().UTC().Format("15:04:05")
		var b strings.Builder
		for _, l := range strings.Split(line, "\n") {
			b.WriteString("[" + stamp + "] " + l + "\n")
		}
		_ = store.AppendJobLog(jobID, b.String())
	}
	rep := NewReporter(appendLine, func(pct int) {
		progress.Store(int32(pct))
		_ = store.UpdateJobProgress(jobID, pct)
	})

	var syncErr error
	func() {
		defer func() {
			if r := recover(); r != nil {
				syncErr = fmt.Errorf("panic: %v", r)
			}
		}()
		syncErr = m.Engine.SyncRepo(ctx, repo, rep)
	}()

	status := "success"
	errMsg := ""
	finalProgress := int(progress.Load())
	switch {
	case syncErr == nil:
		status = "success"
		finalProgress = 100
		rep.Log("Selesai.")
	case a.canceled.Load():
		status = "canceled"
		errMsg = "Dibatalkan oleh pengguna"
		rep.Log(errMsg)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		status = "failed"
		errMsg = "Job melewati batas waktu"
		rep.Log(errMsg)
	default:
		status = "failed"
		errMsg = syncErr.Error()
		rep.Log("Gagal: " + errMsg)
	}
	if errMsg != "" && len(errMsg) > 2000 {
		errMsg = errMsg[:2000] + "..."
	}
	_ = store.FinishJob(jobID, status, errMsg, finalProgress, time.Since(start))
	_ = store.UpdateRepoSync(repo.ID, status, time.Now())
	slog.Info("job selesai", "job_id", jobID, "repo_id", repo.ID, "status", status)
}

func ScheduleDuration(s string) (time.Duration, bool) {
	switch s {
	case "1h":
		return time.Hour, true
	case "6h":
		return 6 * time.Hour, true
	case "24h":
		return 24 * time.Hour, true
	default:
		return 0, false
	}
}

func (m *Manager) CheckSchedules(now time.Time) int {
	repos, err := m.Engine.Store.ListRepos()
	if err != nil {
		slog.Error("scheduler: gagal membaca repo", "err", err)
		return 0
	}
	started := 0
	for _, repo := range repos {
		d, ok := ScheduleDuration(repo.Schedule)
		if !ok {
			continue
		}
		if _, running := m.ActiveJobID(repo.ID); running {
			continue
		}
		if repo.LastSyncAt != nil && now.Sub(*repo.LastSyncAt) < d {
			continue
		}
		if _, err := m.Start(repo.ID); err != nil {
			slog.Error("scheduler: gagal memulai job", "repo_id", repo.ID, "err", err)
			continue
		}
		started++
	}
	return started
}

func (m *Manager) RunScheduler(ctx context.Context) {
	m.CheckSchedules(time.Now())
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			m.CheckSchedules(now.UTC())
		}
	}
}
