package watch

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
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

// keptDays is how many local days of spending the status keeps.
const keptDays = 30

type ProjectStatus struct {
	State         string `json:"state"`
	Error         string `json:"error,omitempty"`
	PlannedTokens int    `json:"planned_tokens,omitempty"`
	Model         string `json:"embedding_model,omitempty"`
	// EmbeddingTokens is the usage received since Since, across service restarts.
	EmbeddingTokens int       `json:"embedding_tokens"`
	Since           time.Time `json:"tokens_since"`
}

type FolderStatus struct {
	Project string    `json:"project,omitempty"`
	State   string    `json:"state"`
	Error   string    `json:"error,omitempty"`
	Checked time.Time `json:"checked,omitzero"`
	// Discovered marks a worktree the service picked up itself.
	Discovered bool `json:"discovered,omitempty"`
}

// status is the file written by the service only.
type status struct {
	Pass     time.Time                 `json:"last_pass,omitzero"`
	Projects map[string]*ProjectStatus `json:"projects"`
	Folders  map[string]*FolderStatus  `json:"folders"`
	// Days holds tokens by local day and embedder model.
	Days map[string]map[string]int `json:"days,omitempty"`
}

// oldestDay is the first of the keptDays local days that end with now.
func oldestDay(now time.Time) string {
	return now.AddDate(0, 0, 1-keptDays).Format(time.DateOnly)
}

// spend adds tokens to the day of now and drops the days that are too old.
func (s *status) spend(now time.Time, model string, tokens int) {
	if tokens == 0 {
		return
	}
	if s.Days == nil {
		s.Days = make(map[string]map[string]int)
	}
	day := now.Format(time.DateOnly)
	if s.Days[day] == nil {
		s.Days[day] = make(map[string]int)
	}
	s.Days[day][model] += tokens
	oldest := oldestDay(now)
	maps.DeleteFunc(s.Days, func(day string, _ map[string]int) bool { return day < oldest })
}

type ListedProject struct {
	Project string `json:"project"`
	ProjectStatus
	CostUSD *float64 `json:"cost_usd,omitempty"`
}

type ListedFolder struct {
	Folder string `json:"folder"`
	FolderStatus
}

type Usage struct {
	EmbeddingTokens int        `json:"embedding_tokens"`
	CostUSD         *float64   `json:"cost_usd,omitempty"`
	Days            []DayUsage `json:"days"`
}

type DayUsage struct {
	Day             string   `json:"day"`
	EmbeddingTokens int      `json:"embedding_tokens"`
	CostUSD         *float64 `json:"cost_usd,omitempty"`
}

type List struct {
	Interval string          `json:"interval"`
	Pass     time.Time       `json:"last_pass,omitzero"`
	Usage    Usage           `json:"usage"`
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
			entry.Discovered = false
		}
		list.Folders = append(list.Folders, ListedFolder{folder, entry})
		if p := s.Projects[entry.Project]; p != nil && !slices.Contains(projects, entry.Project) {
			projects = append(projects, entry.Project)
			listed := ListedProject{Project: entry.Project, ProjectStatus: *p}
			list.Usage.EmbeddingTokens += p.EmbeddingTokens
			if cost, ok := r.cost(p.Model, p.EmbeddingTokens); ok {
				listed.CostUSD = rounded(&cost)
				list.Usage.CostUSD = addCost(list.Usage.CostUSD, cost)
			}
			list.Projects = append(list.Projects, listed)
		}
	}
	for _, folder := range slices.Sorted(maps.Keys(s.Folders)) {
		entry := s.Folders[folder]
		if entry.Discovered && slices.Contains(projects, entry.Project) && !slices.Contains(r.Folders, folder) {
			list.Folders = append(list.Folders, ListedFolder{folder, *entry})
		}
	}
	list.Usage.CostUSD = rounded(list.Usage.CostUSD)
	list.Usage.Days = listDays(r, s.Days, oldestDay(time.Now()))
	return list, nil
}

// listDays totals each kept day of spending, oldest first.
func listDays(r registry, days map[string]map[string]int, oldest string) []DayUsage {
	list := []DayUsage{}
	for _, day := range slices.Sorted(maps.Keys(days)) {
		if day < oldest {
			continue
		}
		usage := DayUsage{Day: day}
		for model, tokens := range days[day] {
			usage.EmbeddingTokens += tokens
			if cost, ok := r.cost(model, tokens); ok {
				usage.CostUSD = addCost(usage.CostUSD, cost)
			}
		}
		usage.CostUSD = rounded(usage.CostUSD)
		list = append(list, usage)
	}
	return list
}

// addCost keeps a nil sum until the first priced amount.
func addCost(sum *float64, cost float64) *float64 {
	if sum != nil {
		cost += *sum
	}
	return &cost
}

// rounded keeps four decimal places for output.
func rounded(cost *float64) *float64 {
	if cost == nil {
		return nil
	}
	value := math.Round(*cost*1e4) / 1e4
	return &value
}
