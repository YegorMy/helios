package index

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/YegorMy/helios/internal/catalog"
	"github.com/YegorMy/helios/internal/semantic"
	"github.com/YegorMy/helios/internal/source"
)

func (s Store) captureSelection() (source.Selection, string, error) {
	data, err := json.Marshal(s.Selection)
	if err != nil {
		return source.Selection{}, "", err
	}
	sum := sha256.Sum256(data)
	return s.Selection, hex.EncodeToString(sum[:]), nil
}

func fileDigest(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

func xorFile(sum *[sha256.Size]byte, path, digest string) {
	contribution := sha256.Sum256([]byte(path + "\x00" + digest))
	for i := range sum {
		sum[i] ^= contribution[i]
	}
}

// CaptureBase reads a full commit and sends its selected files to receive.
func (s Store) CaptureBase(ctx context.Context, revision string, contract semantic.Contract, receive func(string, []byte) error) (catalog.Base, error) {
	selection, policy, err := s.captureSelection()
	if err != nil {
		return catalog.Base{}, err
	}
	base := catalog.Base{View: catalog.View{FamilyID: contract.ID(), Contract: contract, PolicyDigest: policy}}
	var sum [sha256.Size]byte
	base.Version, err = source.ReadCommit(ctx, s.Repo, revision, selection, func(path string, content []byte) error {
		digest := fileDigest(content)
		base.Files = append(base.Files, catalog.File{Path: path, Digest: digest})
		xorFile(&sum, path, digest)
		return receive(path, content)
	})
	if err != nil {
		return catalog.Base{}, err
	}
	base.ContentDigest = hex.EncodeToString(sum[:])
	return base, nil
}

// CaptureDelta reads only changes from the named previous view.
func (s Store) CaptureDelta(ctx context.Context, c *catalog.Catalog, contract semantic.Contract, previousName, revision string, receive func(string, []byte) error) (catalog.Delta, error) {
	selection, policy, err := s.captureSelection()
	if err != nil {
		return catalog.Delta{}, err
	}
	view, err := c.View(ctx, contract, previousName)
	if err != nil {
		return catalog.Delta{}, err
	}
	var version string
	delta, err := captureChanges(ctx, c, view, previousName, policy, receive, func(apply func(source.Change) error) error {
		var err error
		version, err = source.ReadDelta(ctx, s.Repo, view.Version, revision, selection, apply)
		return err
	})
	if err != nil {
		return catalog.Delta{}, err
	}
	delta.Version = version
	delta.WorktreePaths = nil
	return delta, nil
}

// CaptureWorktree prepares a new or existing view for this checkout and ref.
func (s Store) CaptureWorktree(ctx context.Context, c *catalog.Catalog, contract semantic.Contract, receive func(string, []byte) error) (source.Address, catalog.Delta, bool, error) {
	address, head, err := source.ResolveWorktreeSource(ctx, s.Repo)
	if err != nil {
		return source.Address{}, catalog.Delta{}, false, err
	}
	selection, policy, err := s.captureSelection()
	if err != nil {
		return source.Address{}, catalog.Delta{}, false, err
	}
	name := address.String()
	view, err := c.View(ctx, contract, name)
	create := errors.Is(err, sql.ErrNoRows)
	if create {
		name = ""
		view, err = c.View(ctx, contract, name)
	}
	if err != nil {
		return source.Address{}, catalog.Delta{}, false, err
	}
	var paths []string
	delta, err := captureChanges(ctx, c, view, name, policy, receive, func(apply func(source.Change) error) error {
		var err error
		paths, err = source.ReadWorktreeChanges(ctx, address.Root, view.Version, head, view.WorktreePaths, selection, apply)
		return err
	})
	if err != nil {
		return source.Address{}, catalog.Delta{}, false, err
	}
	delta.Version = head
	delta.WorktreePaths = paths
	return address, delta, create, nil
}

func captureChanges(ctx context.Context, c *catalog.Catalog, view catalog.View, previousName, policy string, receive func(string, []byte) error, read func(func(source.Change) error) error) (catalog.Delta, error) {
	if policy != view.PolicyDigest {
		return catalog.Delta{}, fmt.Errorf("selection policy differs from previous view")
	}
	raw, err := hex.DecodeString(view.ContentDigest)
	if err != nil || len(raw) != sha256.Size {
		return catalog.Delta{}, fmt.Errorf("invalid previous content digest")
	}
	var sum [sha256.Size]byte
	copy(sum[:], raw)
	delta := catalog.Delta{View: view}
	err = read(func(change source.Change) error {
		old, exists, err := c.FileDigest(ctx, view.FamilyID, previousName, change.Path)
		if err != nil {
			return err
		}
		if change.Deleted {
			if !exists {
				return nil
			}
			xorFile(&sum, change.Path, old)
			delta.Changes = append(delta.Changes, catalog.Change{Path: change.Path, Deleted: true})
			return nil
		}
		digest := fileDigest(change.Content)
		if exists && old == digest {
			return nil
		}
		if exists {
			xorFile(&sum, change.Path, old)
		}
		xorFile(&sum, change.Path, digest)
		delta.Changes = append(delta.Changes, catalog.Change{Path: change.Path, Digest: digest})
		return receive(change.Path, change.Content)
	})
	if err != nil {
		return catalog.Delta{}, err
	}
	delta.ContentDigest = hex.EncodeToString(sum[:])
	return delta, nil
}
