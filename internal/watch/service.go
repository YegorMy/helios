package watch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/YegorMy/helios/internal/index"
)

type service struct {
	module     string
	statusFile string
	interval   atomic.Int64

	mu       sync.Mutex // guards status, reported and both writers
	status   status
	reported map[string]string
	out, err io.Writer
}

// project is one running observation of a Git project.
type project struct {
	key     string // trees and settings the observation was opened with
	cancel  context.CancelFunc
	stopped bool
	done    chan struct{}
}

func (p *project) finished() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *project) stop() {
	p.stopped = true
	p.cancel()
}

// Serve watches the registered folders until ctx is cancelled.
func Serve(ctx context.Context, module string, out, errOut io.Writer) error {
	path, err := statusPath()
	if err != nil {
		return err
	}
	s := &service{module: module, statusFile: path, out: out, err: errOut, reported: make(map[string]string)}
	s.status, err = loadStatus(path)
	s.report("status", err)
	for _, p := range s.status.Projects {
		p.State, p.Error, p.PlannedTokens = waiting, "", 0
	}
	for _, f := range s.status.Folders {
		f.State, f.Error = waiting, ""
	}
	projects := make(map[string]*project)
	var last *registry
	for ctx.Err() == nil {
		r, _, err := loadRegistry()
		s.report("registry", err)
		if err == nil {
			last = &r
		}
		wait := time.Minute
		if last != nil {
			wait, _ = last.interval() // checked by loadRegistry
			s.interval.Store(int64(wait))
			s.pass(ctx, last.Folders, projects)
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	for _, p := range projects {
		<-p.done
	}
	return nil
}

// pass starts, restarts and stops observations to match the registry.
func (s *service) pass(ctx context.Context, folders []string, projects map[string]*project) {
	trees := make(map[string][]string)
	unavailable := make(map[string]FolderStatus)
	for _, folder := range folders {
		if _, err := os.Stat(folder); os.IsNotExist(err) {
			unavailable[folder] = FolderStatus{State: missing}
			continue
		}
		common, err := index.CommonDir(ctx, folder)
		if err != nil {
			unavailable[folder] = FolderStatus{State: failed, Error: err.Error()}
			continue
		}
		trees[common] = append(trees[common], folder)
	}
	if ctx.Err() != nil {
		return
	}
	s.update(func() {
		s.status.Pass = time.Now()
		for folder, entry := range s.status.Folders {
			if !slices.Contains(folders, folder) && !(entry.Discovered && len(trees[entry.Project]) > 0) {
				delete(s.status.Folders, folder)
			}
		}
		for folder, state := range unavailable {
			entry := s.folder(folder)
			entry.State, entry.Error, entry.Discovered = state.State, state.Error, false
		}
		for common, roots := range trees {
			for _, root := range roots {
				entry := s.folder(root)
				entry.Project, entry.Discovered = common, false
			}
		}
		// Nobody updates a project without available folders.
		for common, entry := range s.status.Projects {
			if _, ok := trees[common]; !ok {
				entry.State, entry.Error, entry.PlannedTokens = waiting, "", 0
			}
		}
	})
	for common, roots := range trees {
		slices.Sort(roots)
		var settings []byte
		path, err := index.ConfigPath(ctx, roots[0])
		if err == nil {
			settings, err = os.ReadFile(path)
		}
		key := fmt.Sprintf("%s\x00%s\x00%v", strings.Join(roots, "\x00"), settings, err)
		old := projects[common]
		if old != nil && old.key == key && !old.stopped && !old.finished() {
			continue
		}
		var after <-chan struct{}
		if old != nil {
			old.stop()
			after = old.done
		}
		projects[common] = s.start(ctx, common, roots, key, after)
	}
	for common, p := range projects {
		if _, ok := trees[common]; ok {
			continue
		}
		p.stop()
		if p.finished() {
			delete(projects, common)
		}
	}
}

// start opens an observation once the previous one of the project has ended.
func (s *service) start(ctx context.Context, common string, roots []string, key string, after <-chan struct{}) *project {
	ctx, cancel := context.WithCancel(ctx)
	p := &project{key: key, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		defer cancel()
		if after != nil {
			<-after
		}
		if ctx.Err() != nil {
			return
		}
		err := s.observe(ctx, common, roots)
		if err == nil || (ctx.Err() != nil && errors.Is(err, context.Canceled)) {
			return
		}
		s.update(func() {
			s.note(common, err)
			if ctx.Err() != nil {
				return
			}
			entry := s.project(common)
			entry.State, entry.Error, entry.PlannedTokens = failed, err.Error(), 0
			for _, root := range roots {
				folder := s.folder(root)
				folder.State, folder.Error = failed, err.Error()
			}
		})
	}()
	return p
}

func (s *service) observe(ctx context.Context, common string, roots []string) error {
	s.update(func() {
		maps.DeleteFunc(s.status.Folders, func(_ string, f *FolderStatus) bool { return f.Discovered && f.Project == common })
		// A failed project keeps its error until an attempt brings a result.
		if entry := s.project(common); entry.State != failed {
			entry.State = updating
			for _, root := range roots {
				folder := s.folder(root)
				folder.State, folder.Error = waiting, ""
			}
		}
	})
	store, err := index.Open(ctx, roots[0])
	if err != nil {
		return err
	}
	profile, err := store.SemanticProfile()
	if err != nil {
		return err
	}
	var model string
	if profile != nil {
		model = profile.Contract.Embedder.Model
	}
	store.Planned = func(tokens int) {
		if tokens == 0 {
			return
		}
		s.update(func() {
			entry := s.project(common)
			entry.State, entry.PlannedTokens = updating, tokens
		})
	}
	observation, err := index.OpenObservation(ctx, store, s.module, roots)
	if err != nil {
		return err
	}
	// The model is recorded once the observation has opened with it.
	s.update(func() { s.project(common).Model = model })
	log := logger(s.out, common)
	return observation.Run(ctx, func() time.Duration { return time.Duration(s.interval.Load()) }, func(result index.ObservationResult) error {
		// Log and status failures never end the observation: that would reset its retry pause.
		s.update(func() {
			s.record(ctx, common, roots, result)
			s.note(common, nil)
			s.note("log", log(result))
		})
		return nil
	})
}

// record applies one pass of an observation to the status. The caller holds mu.
func (s *service) record(ctx context.Context, common string, roots []string, result index.ObservationResult) {
	entry := s.project(common)
	entry.EmbeddingTokens += result.EmbeddingTokens
	entry.PlannedTokens = 0
	now := time.Now()
	s.status.spend(now, entry.Model, result.EmbeddingTokens)
	if ctx.Err() != nil {
		return
	}
	for _, root := range roots {
		folder := s.folder(root)
		folder.State, folder.Error, folder.Discovered = waiting, "", false
		if slices.Contains(result.Group.Checked, root) {
			folder.State, folder.Checked = current, now
		}
		if slices.Contains(result.Group.Removed, root) {
			folder.State = missing
		}
	}
	found := make(map[string]bool)
	discovered := func(root string) *FolderStatus {
		found[root] = true
		folder := s.folder(root)
		folder.Project, folder.Discovered = common, true
		return folder
	}
	for _, root := range result.Group.Discovered {
		folder := discovered(root)
		folder.State, folder.Error = waiting, ""
		if slices.Contains(result.Group.Checked, root) {
			folder.State, folder.Checked = current, now
		}
	}
	problem := errors.Join(result.BaseErr, result.Base.Semantic.Err)
	for _, e := range result.Group.Errors {
		switch {
		case slices.Contains(roots, e.Root):
			folder := s.folder(e.Root)
			folder.State, folder.Error = failed, e.Err.Error()
		case e.Discovered:
			folder := discovered(e.Root)
			folder.State, folder.Error = failed, e.Err.Error()
		default:
			problem = errors.Join(problem, fmt.Errorf("%s: %w", e.Operation, e.Err))
		}
	}
	maps.DeleteFunc(s.status.Folders, func(root string, f *FolderStatus) bool {
		return f.Discovered && f.Project == common && !found[root]
	})
	entry.State, entry.Error = current, ""
	if problem != nil {
		entry.State, entry.Error = failed, problem.Error()
	}
}

// update changes the status under the lock and saves it.
func (s *service) update(change func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change()
	s.note("status", writeJSON(s.statusFile, s.status))
}

func (s *service) project(common string) *ProjectStatus {
	p := s.status.Projects[common]
	if p == nil {
		p = &ProjectStatus{State: waiting, Since: time.Now()}
		s.status.Projects[common] = p
	}
	return p
}

func (s *service) folder(root string) *FolderStatus {
	f := s.status.Folders[root]
	if f == nil {
		f = &FolderStatus{State: waiting}
		s.status.Folders[root] = f
	}
	return f
}

func (s *service) report(source string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.note(source, err)
}

// note prints an error once until it changes. The caller holds mu.
func (s *service) note(source string, err error) {
	if err == nil {
		delete(s.reported, source)
		return
	}
	if s.reported[source] != err.Error() {
		fmt.Fprintf(s.err, "watch %s: %v\n", source, err)
		s.reported[source] = err.Error()
	}
}
