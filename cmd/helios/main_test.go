package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHelp(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"vector", "--help"}, {"lsp", "--help"}} {
		var out bytes.Buffer
		if err := run(context.Background(), args, strings.NewReader(""), &out); err != nil {
			t.Fatal(err)
		}
		if out.String() != usage {
			t.Fatalf("%v: unexpected help %q", args, out.String())
		}
	}
}

func TestInvalidArguments(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{nil, "Usage:"}, {[]string{"unknown"}, "unknown command"},
		{[]string{"vector"}, "--repo is required"}, {[]string{"lsp"}, "--repo is required"},
		{[]string{"mcp"}, "--repo is required"}, {[]string{"prepare"}, "--repo is required"},
		{[]string{"index"}, "unknown command"}, {[]string{"graph"}, "unknown command"},
		{[]string{"watch"}, "exactly one of"}, {[]string{"watch", "--list", "--serve"}, "exactly one of"},
		{[]string{"watch", "--list", "--base-ref", "refs/heads/x"}, "--base-ref requires --folder"},
		{[]string{"watch", "--list", "--code-chunk", "x"}, "--code-chunk requires --serve"},
		{[]string{"watch", "--folder", ""}, "--folder must not be empty"},
		{[]string{"watch", "--repo", "repo"}, "flag provided but not defined"},
		{[]string{"key", "value"}, "key takes no arguments"},
		{[]string{"vector", "--repo", "repo", "extra"}, "unexpected arguments"},
	} {
		var out bytes.Buffer
		err := run(context.Background(), tc.args, strings.NewReader(""), &out)
		if err == nil || !strings.Contains(err.Error(), tc.want) || out.Len() != 0 {
			t.Errorf("%v: output=%q error=%v", tc.args, out.String(), err)
		}
	}
}

func TestCLIExit(t *testing.T) {
	if os.Getenv("HELIOS_CLI_TEST") == "1" {
		os.Args = []string{"helios", "lsp"}
		main()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestCLIExit$")
	cmd.Env = append(os.Environ(), "HELIOS_CLI_TEST=1", "HOME="+t.TempDir())
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() == 0 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "--repo is required") {
		t.Fatalf("exit=%v stdout=%q stderr=%q", err, stdout.String(), stderr.String())
	}
}

func TestConfigPath(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(base, "cache"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	repo := filepath.Join(base, "repo")
	subdir := filepath.Join(repo, "web")
	if err := os.MkdirAll(subdir, 0700); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", repo, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %s: %v", out, err)
	}
	var out bytes.Buffer
	if err := run(context.Background(), []string{"config-path", "--repo", repo}, strings.NewReader(""), &out); err != nil {
		t.Fatal(err)
	}
	path := strings.TrimSuffix(out.String(), "\n")
	configDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	common, err := filepath.EvalSymlinks(filepath.Join(repo, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	id := sha256.Sum256([]byte(common))
	if want := filepath.Join(configDir, "helios", "projects", fmt.Sprintf("%x.json", id)); path != want || out.String() != path+"\n" {
		t.Fatalf("config path=%q want=%q", out.String(), want)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("config-path created settings directory: %v", err)
	}
	for _, command := range []string{"config-path", "lsp", "vector"} {
		out.Reset()
		err := run(context.Background(), []string{command, "--repo", subdir}, strings.NewReader("{}"), &out)
		if err == nil || !strings.Contains(err.Error(), "checkout root") || out.Len() != 0 {
			t.Fatalf("%s subdirectory: output=%q error=%v", command, out.String(), err)
		}
	}
}
