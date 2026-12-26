package watch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/YegorMy/helios/internal/index"
	"github.com/zalando/go-keyring"
)

type fixture struct {
	t    *testing.T
	root string
	repo string
}

const localTemplate = `{"embedder":{"provider":"local","dimensions":16},"text_chunk_lines":1}`

// newFixture makes a repository with an origin and a registry with a template.
func newFixture(t *testing.T, semantic string) fixture {
	t.Helper()
	keyring.MockInit()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	f := fixture{t: t, root: root, repo: filepath.Join(root, "repo")}
	f.git(root, "init", "-q", "-b", "trunk", f.repo)
	f.write(filepath.Join(f.repo, "a.md"), "first\n")
	if err := os.Mkdir(filepath.Join(f.repo, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	f.git(f.repo, "add", "a.md")
	f.git(f.repo, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "A")
	origin := filepath.Join(root, "origin.git")
	f.git(root, "clone", "-q", "--bare", f.repo, origin)
	f.git(f.repo, "remote", "add", "origin", origin)
	f.git(f.repo, "fetch", "-q", "origin")
	f.write(f.registry(), fmt.Sprintf(`{"interval":"50ms","project":{"semantic":%s,"storage":{"directory":%q}},"folders":[]}`, semantic, filepath.Join(root, "data")))
	return f
}

func (f fixture) git(dir string, args ...string) {
	f.t.Helper()
	if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
		f.t.Fatalf("git %v: %s: %v", args, out, err)
	}
}

func (f fixture) write(path, text string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		f.t.Fatal(err)
	}
}

func (f fixture) read(path string) string {
	f.t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func (f fixture) registry() string {
	f.t.Helper()
	path, err := registryPath()
	if err != nil {
		f.t.Fatal(err)
	}
	return path
}

type buffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}

// serve starts the service and returns its log and a stop that waits for exit.
func (f fixture) serve() (*buffer, func()) {
	f.t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	out, errOut := &buffer{}, &buffer{}
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, "", out, errOut) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					f.t.Errorf("serve: %v", err)
				}
			case <-time.After(20 * time.Second):
				f.t.Error("service did not stop")
			}
			f.t.Logf("log:\n%s\nstderr:\n%s", out, errOut)
		})
	}
	f.t.Cleanup(stop)
	return out, stop
}

func eventually(t *testing.T, what string, ok func(List) bool) List {
	t.Helper()
	var list List
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		var err error
		if list, err = ReadList(); err == nil && ok(list) {
			return list
		}
	}
	t.Fatalf("timed out waiting for %s: %+v", what, list)
	return list
}

func states(want ...string) func(List) bool {
	return func(l List) bool {
		if len(l.Folders) != len(want) {
			return false
		}
		for i, state := range want {
			if l.Folders[i].State != state {
				return false
			}
		}
		return true
	}
}

func TestFolders(t *testing.T) {
	f := newFixture(t, localTemplate)
	ctx := context.Background()
	added, err := Add(ctx, filepath.Join(f.repo, "sub"), "")
	if err != nil || added.Folder != f.repo {
		t.Fatalf("add: %+v %v", added, err)
	}
	if text := f.read(added.Settings); !strings.Contains(text, `"base_ref": "refs/remotes/origin/trunk"`) || !strings.Contains(text, `"dimensions": 16`) {
		t.Fatalf("settings: %s", text)
	}
	if _, err := index.Open(ctx, f.repo); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(ctx, f.repo, ""); err != nil {
		t.Fatal(err)
	}
	r, _, err := loadRegistry()
	if err != nil || len(r.Folders) != 1 || r.Interval != "50ms" || r.Project == nil {
		t.Fatalf("registry: %+v %v", r, err)
	}
	if _, err := Add(ctx, f.repo, "refs/heads/trunk"); err == nil || !strings.Contains(err.Error(), added.Settings) {
		t.Fatalf("base ref for existing settings: %v", err)
	}

	other := filepath.Join(f.root, "other")
	f.git(f.root, "clone", "-q", f.repo, other)
	f.git(other, "remote", "remove", "origin")
	before := f.read(f.registry())
	if _, err := Add(ctx, other, ""); err == nil || !strings.Contains(err.Error(), "--base-ref") {
		t.Fatalf("without origin: %v", err)
	}
	settings, err := index.ConfigPath(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(settings); !os.IsNotExist(err) || f.read(f.registry()) != before {
		t.Fatalf("failed add changed files: %v", err)
	}

	if err := os.RemoveAll(f.repo); err != nil {
		t.Fatal(err)
	}
	if removed, err := Remove(ctx, f.repo); err != nil || removed.Folder != f.repo {
		t.Fatalf("remove: %+v %v", removed, err)
	}
	if _, err := Remove(ctx, f.repo); err == nil {
		t.Fatal("removed a folder that is not connected")
	}
}

func TestConcurrentFolders(t *testing.T) {
	f := newFixture(t, localTemplate)
	ctx := context.Background()
	if _, err := Add(ctx, f.repo, ""); err != nil {
		t.Fatal(err)
	}
	var want []string
	for i := range 8 {
		repo := filepath.Join(f.root, fmt.Sprintf("p%d", i))
		f.git(f.root, "clone", "-q", filepath.Join(f.root, "origin.git"), repo)
		want = append(want, repo)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	run := func(change func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := change(); err != nil {
				t.Error(err)
			}
		}()
	}
	for _, repo := range want {
		run(func() error { _, err := Add(ctx, repo, ""); return err })
	}
	run(func() error { _, err := Remove(ctx, f.repo); return err })
	close(start)
	wg.Wait()
	r, _, err := loadRegistry()
	slices.Sort(r.Folders)
	if err != nil || !slices.Equal(r.Folders, want) {
		t.Fatalf("registry: %v %v", r.Folders, err)
	}
}

func TestServe(t *testing.T) {
	f := newFixture(t, localTemplate)
	ctx := context.Background()
	out, stop := f.serve()
	added, err := Add(ctx, f.repo, "")
	if err != nil {
		t.Fatal(err)
	}
	first := eventually(t, "first index", states(current))
	if p := first.Projects; len(p) != 1 || p[0].State != current || first.Pass.IsZero() || first.Folders[0].Checked.IsZero() {
		t.Fatalf("first: %+v", first)
	}
	published := func() int { return strings.Count(out.String(), `"published"`) }
	count := published()
	registry := f.read(f.registry())
	f.write(f.registry(), "{")
	f.write(filepath.Join(f.repo, "a.md"), "edited\n")
	for deadline := time.Now().Add(20 * time.Second); published() == count; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no publication with a broken registry")
		}
	}
	f.write(f.registry(), registry)

	settings := f.read(added.Settings)
	f.write(added.Settings, "{")
	broken := eventually(t, "settings error", states(failed))
	if !strings.Contains(broken.Projects[0].Error, "parse project settings") {
		t.Fatalf("broken: %+v", broken)
	}
	f.write(added.Settings, settings)
	eventually(t, "recovery", states(current))

	tree := filepath.Join(f.root, "tree")
	f.git(f.repo, "worktree", "add", "-q", "-b", "other", tree)
	if _, err := Add(ctx, tree, ""); err != nil {
		t.Fatal(err)
	}
	eventually(t, "second tree", states(current, current))
	if err := os.RemoveAll(tree); err != nil {
		t.Fatal(err)
	}
	eventually(t, "missing tree", states(current, missing))
	if err := os.RemoveAll(f.repo); err != nil {
		t.Fatal(err)
	}
	eventually(t, "project without folders", func(l List) bool {
		return states(missing, missing)(l) && len(l.Projects) == 1 && l.Projects[0].State == waiting && l.Projects[0].Error == ""
	})
	stop()
}

func TestServeDiscovers(t *testing.T) {
	f := newFixture(t, localTemplate)
	ctx := context.Background()
	if _, err := Add(ctx, f.repo, ""); err != nil {
		t.Fatal(err)
	}
	out, stop := f.serve()
	eventually(t, "first index", states(current))

	tree := filepath.Join(f.root, "tree")
	f.git(f.repo, "worktree", "add", "-q", "-b", "other", tree)
	found := eventually(t, "discovered tree", states(current, current))
	if e := found.Folders[1]; e.Folder != tree || !e.Discovered || e.Checked.IsZero() || found.Folders[0].Discovered {
		t.Fatalf("discovered: %+v", found)
	}
	entry, err := json.Marshal(found.Folders[1])
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("discovered entry: %s", entry)

	orphan := filepath.Join(f.root, "orphan")
	f.git(f.repo, "worktree", "add", "-q", "--orphan", "-b", "empty", orphan)
	broken := eventually(t, "discovered error", states(current, failed, current))
	if e := broken.Folders[1]; e.Folder != orphan || !e.Discovered || e.Error == "" || broken.Projects[0].State != current {
		t.Fatalf("broken: %+v", broken)
	}

	if _, err := Add(ctx, tree, ""); err != nil {
		t.Fatal(err)
	}
	connected := eventually(t, "connected tree", states(current, current))
	if e := connected.Folders[1]; e.Folder != tree || e.Discovered {
		t.Fatalf("connected: %+v", connected)
	}
	stop()
	if !strings.Contains(out.String(), `"discovered"`) {
		t.Fatalf("log: %s", out)
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestServeVoyage(t *testing.T) {
	f := newFixture(t, `{"embedder":{"provider":"voyageai","model":"test","deployment_revision":"1","dimensions":2,"endpoint":"https://api.voyageai.com/v1/embeddings"},"reranker":{"provider":"voyageai","model":"r","endpoint":"https://api.voyageai.com/v1/rerank","candidate_limit":30},"allow_voyage":true}`)
	t.Setenv("VOYAGEAI_API_KEY", "fixture-key")
	var mu sync.Mutex
	fail := false
	old := http.DefaultTransport
	http.DefaultTransport = transport(func(r *http.Request) (*http.Response, error) {
		var body struct {
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return nil, err
		}
		mu.Lock()
		defer mu.Unlock()
		status, response := 200, `{"data":[{"index":0,"embedding":[1,2]}],"usage":{"total_tokens":17}}`
		if fail {
			status, response = 503, `{}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(response)), Header: make(http.Header)}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	if err := changeRegistry(context.Background(), func(r *registry) (bool, error) {
		r.Prices = map[string]float64{"test": 1000}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := Add(context.Background(), f.repo, ""); err != nil {
		t.Fatal(err)
	}
	_, stop := f.serve()
	first := eventually(t, "first index", states(current))
	if p := first.Projects[0]; p.EmbeddingTokens != 17 || p.Since.IsZero() || p.Model != "test" || p.CostUSD == nil || *p.CostUSD != 0.017 {
		t.Fatalf("first: %+v", p)
	}
	mu.Lock()
	fail = true
	mu.Unlock()
	f.write(filepath.Join(f.repo, "a.md"), "edited\n")
	paused := eventually(t, "pause", func(l List) bool {
		return states(waiting)(l) && strings.Contains(l.Projects[0].Error, "paused until")
	})
	if p := paused.Projects[0]; p.State != failed || p.EmbeddingTokens != 17 {
		t.Fatalf("paused: %+v", p)
	}
	stop()
	mu.Lock()
	fail = false
	mu.Unlock()
	_, stop = f.serve()
	total := eventually(t, "usage after restart", func(l List) bool {
		return states(current)(l) && l.Projects[0].EmbeddingTokens == 34
	})
	if !total.Projects[0].Since.Equal(first.Projects[0].Since) {
		t.Fatalf("since: %v %v", first.Projects[0].Since, total.Projects[0].Since)
	}
	daily := 0
	for _, day := range total.Usage.Days {
		daily += day.EmbeddingTokens
	}
	if u := total.Usage; u.EmbeddingTokens != 34 || u.CostUSD == nil || *u.CostUSD != 0.034 || daily != 34 {
		t.Fatalf("usage: %+v", u)
	}
	stop()
}

func TestListCost(t *testing.T) {
	f := newFixture(t, localTemplate)
	f.write(f.registry(), `{"usd_per_million_tokens":{"priced":0.12},"folders":["/a","/b","/c"]}`)
	path, err := statusPath()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	day := func(ago int) string { return now.AddDate(0, 0, -ago).Format(time.DateOnly) }
	// The day 40 days back is too old to list.
	f.write(path, fmt.Sprintf(`{
		"projects":{
			"a":{"state":"current","embedding_model":"priced","embedding_tokens":400},
			"b":{"state":"current","embedding_model":"priced","embedding_tokens":400},
			"c":{"state":"current","embedding_model":"free","embedding_tokens":1000}},
		"folders":{"/a":{"project":"a"},"/b":{"project":"b"},"/c":{"project":"c"}},
		"days":{
			%q:{"priced":352469,"free":1000},
			%q:{"free":7},
			%q:{"priced":5640000},
			%q:{"priced":9}}}`, day(0), day(2), day(1), day(40)))
	list, err := ReadList()
	if err != nil {
		t.Fatal(err)
	}
	// Each project rounds to zero, their sum does not.
	got, err := json.Marshal(struct {
		Usage    Usage
		Projects []ListedProject
	}{list.Usage, list.Projects})
	if err != nil {
		t.Fatal(err)
	}
	since := `"tokens_since":"0001-01-01T00:00:00Z"`
	want := `{"Usage":{"embedding_tokens":1800,"cost_usd":0.0001,"days":[` +
		`{"day":"` + day(2) + `","embedding_tokens":7},` +
		`{"day":"` + day(1) + `","embedding_tokens":5640000,"cost_usd":0.6768},` +
		`{"day":"` + day(0) + `","embedding_tokens":353469,"cost_usd":0.0423}]},"Projects":[` +
		`{"project":"a","state":"current","embedding_model":"priced","embedding_tokens":400,` + since + `,"cost_usd":0},` +
		`{"project":"b","state":"current","embedding_model":"priced","embedding_tokens":400,` + since + `,"cost_usd":0},` +
		`{"project":"c","state":"current","embedding_model":"free","embedding_tokens":1000,` + since + `}]}`
	if string(got) != want {
		t.Fatalf("list: %s", got)
	}
	full, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("--list: %s", full)
}

func TestSpendKeepsRecentDays(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	var s status
	s.spend(now.AddDate(0, 0, -30), "m", 1)
	s.spend(now.AddDate(0, 0, -29), "m", 2)
	s.spend(now.AddDate(0, 0, -1), "m", 3)
	s.spend(now, "m", 4)
	s.spend(now, "m", 5)
	s.spend(now.AddDate(0, 0, 1), "m", 0)
	want := map[string]map[string]int{"2026-11-24": {"m": 2}, "2026-12-22": {"m": 3}, "2026-12-23": {"m": 9}}
	if !reflect.DeepEqual(s.Days, want) {
		t.Fatalf("days: %v", s.Days)
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestLogger(t *testing.T) {
	var out bytes.Buffer
	log := logger(&out, "common")
	result := index.ObservationResult{Group: index.GroupResult{Remaining: 1}}
	for _, tokens := range []int{0, 17, 0} {
		result.EmbeddingTokens = tokens
		if err := log(result); err != nil {
			t.Fatal(err)
		}
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], `"project":"common"`) || !strings.Contains(lines[1], `"embedding_tokens":17`) {
		t.Fatalf("lines: %q", out.String())
	}
	failure := errors.New("writer failed")
	if err := logger(failingWriter{failure}, "common")(result); !errors.Is(err, failure) {
		t.Fatalf("writer: %v", err)
	}
}
