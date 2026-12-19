package catalog

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/YegorMy/helios/internal/semantic"
	_ "modernc.org/sqlite"
)

type Catalog struct {
	db *sql.DB
}

type File struct {
	Path   string
	Digest string
}

type Base struct {
	FamilyID      string
	Contract      semantic.Contract
	Version       string
	PolicyDigest  string
	ContentDigest string
	Files         []File
}

func connect(path string) (*Catalog, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: absolute}
	query := u.Query()
	query.Set("mode", "rw")
	query.Add("_pragma", "foreign_keys(1)")
	u.RawQuery = query.Encode()
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return &Catalog{db: db}, nil
}

// Create initializes a new catalog without opening an existing file.
func Create(ctx context.Context, path string) (*Catalog, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	c, err := connect(path)
	if err != nil {
		return nil, err
	}
	_, err = c.db.ExecContext(ctx, `
CREATE TABLE families (
  id TEXT PRIMARY KEY, contract BLOB NOT NULL UNIQUE,
  version TEXT NOT NULL, policy_digest TEXT NOT NULL, content_digest TEXT NOT NULL
);
CREATE TABLE files (
  family TEXT NOT NULL, path TEXT NOT NULL, digest TEXT NOT NULL,
  PRIMARY KEY (family, path), FOREIGN KEY (family) REFERENCES families(id)
);
CREATE TABLE vectors (
  family TEXT NOT NULL, key BLOB NOT NULL, value BLOB NOT NULL,
  PRIMARY KEY (family, key), FOREIGN KEY (family) REFERENCES families(id)
);
CREATE TABLE occurrences (
  family TEXT NOT NULL, path TEXT NOT NULL, ordinal INTEGER NOT NULL,
  start_line INTEGER NOT NULL, end_line INTEGER NOT NULL, text TEXT NOT NULL,
  language TEXT NOT NULL, kind TEXT NOT NULL, scope TEXT NOT NULL, key BLOB NOT NULL,
  PRIMARY KEY (family, path, ordinal),
  FOREIGN KEY (family, path) REFERENCES files(family, path),
  FOREIGN KEY (family, key) REFERENCES vectors(family, key)
);`)
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// Open opens an existing catalog; it never creates the file.
func Open(ctx context.Context, path string) (*Catalog, error) {
	c, err := connect(path)
	if err != nil {
		return nil, err
	}
	if err := c.db.PingContext(ctx); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Catalog) Close() error { return c.db.Close() }

// SaveBase writes the first base for a contract in one transaction.
func (c *Catalog) SaveBase(ctx context.Context, base Base, result semantic.Result) error {
	contract, err := json.Marshal(base.Contract)
	if err != nil {
		return err
	}
	id := base.Contract.ID()
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO families VALUES (?, ?, ?, ?, ?)`,
		id, contract, base.Version, base.PolicyDigest, base.ContentDigest)
	if err != nil {
		return err
	}
	for _, file := range base.Files {
		if _, err := tx.ExecContext(ctx, `INSERT INTO files VALUES (?, ?, ?)`, id, file.Path, file.Digest); err != nil {
			return err
		}
	}
	for _, vector := range result.NewVectors {
		value := make([]byte, 4*len(vector.Values))
		for i, v := range vector.Values {
			binary.LittleEndian.PutUint32(value[i*4:], math.Float32bits(v))
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO vectors VALUES (?, ?, ?)`, id, vector.Key[:], value); err != nil {
			return err
		}
	}
	ordinals := make(map[string]int)
	for _, o := range result.Occurrences {
		_, err := tx.ExecContext(ctx, `INSERT INTO occurrences VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, o.Path, ordinals[o.Path], o.StartLine, o.EndLine, o.Text, o.Language, o.Kind, o.Scope, o.Key[:])
		if err != nil {
			return err
		}
		ordinals[o.Path]++
	}
	return tx.Commit()
}

// Base returns sql.ErrNoRows when no base matches the contract.
func (c *Catalog) Base(ctx context.Context, contract semantic.Contract) (Base, error) {
	data, err := json.Marshal(contract)
	if err != nil {
		return Base{}, err
	}
	base := Base{Contract: contract}
	err = c.db.QueryRowContext(ctx, `SELECT id, version, policy_digest, content_digest FROM families WHERE contract = ?`, data).
		Scan(&base.FamilyID, &base.Version, &base.PolicyDigest, &base.ContentDigest)
	if err != nil {
		return Base{}, err
	}
	rows, err := c.db.QueryContext(ctx, `SELECT path, digest FROM files WHERE family = ? ORDER BY path`, base.FamilyID)
	if err != nil {
		return Base{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var f File
		if err := rows.Scan(&f.Path, &f.Digest); err != nil {
			return Base{}, err
		}
		base.Files = append(base.Files, f)
	}
	return base, rows.Err()
}

// Find returns only requested keys, suitable for semantic.Prepare.
func (c *Catalog) Find(ctx context.Context, familyID string, keys []semantic.Key) (map[semantic.Key]struct{}, error) {
	found := make(map[semantic.Key]struct{})
	const batch = 400
	for start := 0; start < len(keys); start += batch {
		end := min(start+batch, len(keys))
		args := make([]any, 1, end-start+1)
		args[0] = familyID
		for i := start; i < end; i++ {
			args = append(args, keys[i][:])
		}
		query := `SELECT key FROM vectors WHERE family = ? AND key IN (` + strings.TrimSuffix(strings.Repeat("?,", end-start), ",") + `)`
		rows, err := c.db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var raw []byte
			if err := rows.Scan(&raw); err != nil {
				rows.Close()
				return nil, err
			}
			var key semantic.Key
			copy(key[:], raw)
			found[key] = struct{}{}
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return found, nil
}

// Walk visits occurrences in path and per-file order without loading the index.
func (c *Catalog) Walk(ctx context.Context, familyID string, visit func(semantic.Occurrence, []float32) error) error {
	rows, err := c.db.QueryContext(ctx, `SELECT o.path, o.start_line, o.end_line, o.text,
o.language, o.kind, o.scope, o.key, v.value FROM occurrences o
JOIN vectors v ON v.family = o.family AND v.key = o.key
WHERE o.family = ? ORDER BY o.path, o.ordinal`, familyID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var o semantic.Occurrence
		var key, value []byte
		if err := rows.Scan(&o.Path, &o.StartLine, &o.EndLine, &o.Text, &o.Language, &o.Kind, &o.Scope, &key, &value); err != nil {
			return err
		}
		if len(key) != len(o.Key) || len(value)%4 != 0 {
			return fmt.Errorf("invalid stored vector")
		}
		copy(o.Key[:], key)
		values := make([]float32, len(value)/4)
		for i := range values {
			values[i] = math.Float32frombits(binary.LittleEndian.Uint32(value[i*4:]))
		}
		if err := visit(o, values); err != nil {
			return err
		}
	}
	return rows.Err()
}
