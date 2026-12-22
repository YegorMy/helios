package watch

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const (
	current  = "current"
	updating = "updating"
	failed   = "error"
	waiting  = "waiting"
	missing  = "missing"
)

type ProjectStatus struct {
	State         string `json:"state"`
	Error         string `json:"error,omitempty"`
	PlannedTokens int    `json:"planned_tokens,omitempty"`
	// EmbeddingTokens is the usage received since Since, across service restarts.
	EmbeddingTokens int       `json:"embedding_tokens"`
	Since           time.Time `json:"tokens_since"`
}

type FolderStatus struct {
	Project string    `json:"project,omitempty"`
	State   string    `json:"state"`
	Error   string    `json:"error,omitempty"`
	Checked time.Time `json:"checked,omitzero"`
}

// status is the file written by the service only.
type status struct {
	Pass     time.Time                 `json:"last_pass,omitzero"`
	Projects map[string]*ProjectStatus `json:"projects"`
	Folders  map[string]*FolderStatus  `json:"folders"`
}

type ListedProject struct {
	Project string `json:"project"`
	ProjectStatus
}

type ListedFolder struct {
	Folder string `json:"folder"`
	FolderStatus
}

type List struct {
	Interval string          `json:"interval"`
	Pass     time.Time       `json:"last_pass,omitzero"`
	Projects []ListedProject `json:"projects"`
	Folders  []ListedFolder  `json:"folders"`
}

func statusPath() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("cache directory: %w", err)
	}
	return filepath.Join(dir, "helios", "watch-status.json"), nil
}

func loadStatus(path string) (status, error) {
	var s status
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &s)
	} else if os.IsNotExist(err) {
		err = nil
	}
	if err != nil {
		s = status{}
		err = fmt.Errorf("read %s: %w", path, err)
	}
	if s.Projects == nil {
		s.Projects = make(map[string]*ProjectStatus)
	}
	if s.Folders == nil {
		s.Folders = make(map[string]*FolderStatus)
	}
	return s, err
}

// ReadList joins the registry with the last status written by the service.
func ReadList() (List, error) {
	r, _, err := loadRegistry()
	if err != nil {
		return List{}, err
	}
	path, err := statusPath()
	if err != nil {
		return List{}, err
	}
	s, err := loadStatus(path)
	if err != nil {
		return List{}, err
	}
	list := List{Interval: r.Interval, Pass: s.Pass, Projects: []ListedProject{}, Folders: []ListedFolder{}}
	if list.Interval == "" {
		list.Interval = defaultInterval
	}
	var projects []string
	for _, folder := range r.Folders {
		entry := FolderStatus{State: waiting}
		if found := s.Folders[folder]; found != nil {
			entry = *found
		}
		list.Folders = append(list.Folders, ListedFolder{folder, entry})
		if p := s.Projects[entry.Project]; p != nil && !slices.Contains(projects, entry.Project) {
			projects = append(projects, entry.Project)
			list.Projects = append(list.Projects, ListedProject{entry.Project, *p})
		}
	}
	return list, nil
}
