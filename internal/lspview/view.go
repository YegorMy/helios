package lspview

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/YegorMy/helios/internal/lspclient"
	"github.com/YegorMy/helios/internal/source"
)

type Skipped struct {
	Path    int `json:"path"`
	Size    int `json:"size"`
	Content int `json:"content"`
}

type Summary struct {
	Digest       string  `json:"digest"`
	SourceRoot   string  `json:"source_root"`
	MaxFileBytes int64   `json:"max_file_bytes"`
	Included     int     `json:"included"`
	Skipped      Skipped `json:"skipped"`
}

type View struct {
	Documents Documents
	Session   *lspclient.Session
	Summary   Summary
	lock      *os.File
	metaPath  string
	meta      metadata
}

type metadata struct {
	Root string          `json:"root"`
	Key  string          `json:"key"`
	Mark *lspclient.Mark `json:"mark,omitempty"`
}

func Open(ctx context.Context, dir string, cfg lspclient.Config, sel source.Selection, snap source.Snapshot, paths []string) (_ *View, err error) {
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock, err := lockSlot(ctx, filepath.Join(dir, cfg.Server+".lock"))
	if err != nil {
		return nil, err
	}
	v := &View{lock: lock, metaPath: filepath.Join(dir, cfg.Server+".json")}
	defer func() {
		if err != nil {
			err = errors.Join(err, v.Close())
		}
	}()

	key, digest, names, err := fingerprints(sel, cfg, snap)
	if err != nil {
		return nil, err
	}
	v.Summary = Summary{Digest: digest, SourceRoot: sel.SourceRoot, MaxFileBytes: sel.MaxFileBytes}
	for path := range snap.Files {
		if Server(path) == cfg.Server {
			v.Summary.Included++
		}
	}
	for path, reason := range snap.Skipped {
		if Server(path) != cfg.Server {
			continue
		}
		switch reason {
		case "path":
			v.Summary.Skipped.Path++
		case "size":
			v.Summary.Skipped.Size++
		case "content":
			v.Summary.Skipped.Content++
		}
	}
	data, readErr := os.ReadFile(v.metaPath)
	if readErr == nil {
		if err = json.Unmarshal(data, &v.meta); err != nil {
			return nil, err
		}
	} else if !os.IsNotExist(readErr) {
		return nil, readErr
	}
	if v.meta.Key != key || v.meta.Root == "" || (cfg.Server == "rust-analyzer" && v.meta.Mark == nil) {
		v.meta = metadata{}
		root, createErr := os.MkdirTemp(dir, cfg.Server+"-root-")
		if createErr != nil {
			return nil, createErr
		}
		v.meta.Root = root
		v.meta.Key = key
		for _, name := range names {
			dest := filepath.Join(root, relative(sel.SourceRoot, name))
			if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
				return nil, err
			}
			if err = os.WriteFile(dest, snap.Files[name], 0600); err != nil {
				return nil, err
			}
		}
	}
	root, err := filepath.EvalSymlinks(v.meta.Root)
	if err != nil {
		return nil, err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	v.meta.Root = root
	v.Documents = Documents{Root: root, SourceRoot: sel.SourceRoot, Snapshot: snap}
	previous := v.meta.Mark
	if cfg.Server == "rust-analyzer" {
		v.meta.Mark = nil
	}
	if err = v.save(); err != nil {
		return nil, err
	}
	if err = removeOtherRoots(dir, cfg.Server, root); err != nil {
		return nil, err
	}
	v.Session, err = lspclient.Dial(ctx, cfg, root, previous)
	if err != nil {
		return nil, err
	}
	if cfg.Server == "rust-analyzer" {
		v.meta.Mark = v.Session.Mark()
		if err = v.save(); err != nil {
			return nil, err
		}
	}
	open := make(map[string]bool)
	for _, name := range paths {
		if _, ok := snap.Files[name]; ok && Server(name) == cfg.Server {
			open[name] = true
		}
	}
	for _, name := range names {
		if Server(name) != cfg.Server {
			continue
		}
		base, readErr := os.ReadFile(filepath.Join(root, relative(sel.SourceRoot, name)))
		if readErr != nil {
			return nil, readErr
		}
		if !bytes.Equal(base, snap.Files[name]) {
			open[name] = true
		}
		if open[name] {
			if err = v.Session.Client.DidOpen(ctx, v.Documents.URI(name), LanguageID(name), 1, string(snap.Files[name])); err != nil {
				return nil, err
			}
		}
	}
	return v, nil
}

func (v *View) Close() error {
	if v.lock == nil {
		return nil
	}
	var err error
	if v.Session != nil {
		if mark := v.Session.Mark(); mark != nil {
			v.meta.Mark = mark
			err = v.save()
		}
		err = errors.Join(err, v.Session.Close())
		v.Session = nil
	}
	err = errors.Join(err, syscall.Flock(int(v.lock.Fd()), syscall.LOCK_UN), v.lock.Close())
	v.lock = nil
	return err
}

func (v *View) save() error {
	data, err := json.Marshal(v.meta)
	if err != nil {
		return err
	}
	return os.WriteFile(v.metaPath, data, 0600)
}

func lockSlot(ctx context.Context, path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for {
		if err = ctx.Err(); err != nil {
			_ = f.Close()
			return nil, err
		}
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return f, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			_ = f.Close()
			return nil, err
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = f.Close()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func fingerprints(sel source.Selection, cfg lspclient.Config, snap source.Snapshot) (string, string, []string, error) {
	names := make([]string, 0, len(snap.Files))
	for name := range snap.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	key, digest := sha256.New(), sha256.New()
	settings, err := json.Marshal(struct {
		Selection source.Selection
		Options   lspclient.Options
	}{sel, cfg.Options})
	if err != nil {
		return "", "", nil, err
	}
	writeHash(key, settings)
	for _, name := range names {
		writeHash(key, []byte(name))
		writeHash(digest, []byte(name))
		writeHash(digest, snap.Files[name])
		if Server(name) != cfg.Server {
			writeHash(key, snap.Files[name])
		}
	}
	return hex.EncodeToString(key.Sum(nil)), hex.EncodeToString(digest.Sum(nil)), names, nil
}

func writeHash(h hash.Hash, value []byte) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(value)))
	_, _ = h.Write(size[:])
	_, _ = h.Write(value)
}

func relative(root, name string) string {
	if root != "." {
		name = strings.TrimPrefix(name, filepath.ToSlash(root)+"/")
	}
	return filepath.FromSlash(name)
}

func removeOtherRoots(dir, server, keep string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), server+"-root-") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		canonical, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		if canonical != keep {
			if err := os.RemoveAll(path); err != nil {
				return fmt.Errorf("remove old LSP root: %w", err)
			}
		}
	}
	return nil
}
