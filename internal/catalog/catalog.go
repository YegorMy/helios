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
	"time"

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

type View struct {
	FamilyID      string
	Contract      semantic.Contract
	Version       string
	PolicyDigest  string
	ContentDigest string
	WorktreePaths []string
}

type Base struct {
	View
	Files []File
}

type Change struct {
	Path    string
	Digest  string
	Deleted bool
}

type Delta struct {
	View
	Changes []Change
}

type Retention struct {
	Owner   *string
	CacheAt *time.Time
}

type MaintenanceView struct {
	FamilyID     string
	Name         string
	Version      string
	Owners       []string
	CacheAt      *time.Time
	CacheExpired bool
	Occurrences  int64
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
	query.Add("_pragma", "busy_timeout(10000)")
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
  id TEXT PRIMARY KEY, contract BLOB NOT NULL UNIQUE
);
CREATE TABLE views (
  family TEXT NOT NULL, name TEXT NOT NULL, version TEXT NOT NULL,
  policy_digest TEXT NOT NULL, content_digest TEXT NOT NULL, worktree_paths BLOB NOT NULL,
  PRIMARY KEY (family, name), FOREIGN KEY (family) REFERENCES families(id)
);
CREATE TABLE view_owners (
  family TEXT NOT NULL, view TEXT NOT NULL, owner TEXT NOT NULL,
  PRIMARY KEY (family, view, owner), FOREIGN KEY (family, view) REFERENCES views(family, name)
);
CREATE TABLE view_cache (
  family TEXT NOT NULL, view TEXT NOT NULL, used_seconds INTEGER NOT NULL, used_nanos INTEGER NOT NULL,
  PRIMARY KEY (family, view), FOREIGN KEY (family, view) REFERENCES views(family, name)
);
CREATE TABLE files (
  family TEXT NOT NULL, view TEXT NOT NULL, path TEXT NOT NULL, digest TEXT,
  PRIMARY KEY (family, view, path), FOREIGN KEY (family, view) REFERENCES views(family, name)
);
CREATE TABLE vectors (
  family TEXT NOT NULL, key BLOB NOT NULL, value BLOB NOT NULL,
  PRIMARY KEY (family, key), FOREIGN KEY (family) REFERENCES families(id)
);
CREATE TABLE occurrences (
  family TEXT NOT NULL, view TEXT NOT NULL, path TEXT NOT NULL, ordinal INTEGER NOT NULL,
  start_line INTEGER NOT NULL, end_line INTEGER NOT NULL, text TEXT NOT NULL,
  language TEXT NOT NULL, kind TEXT NOT NULL, scope TEXT NOT NULL, key BLOB NOT NULL,
  PRIMARY KEY (family, view, path, ordinal),
  FOREIGN KEY (family, view, path) REFERENCES files(family, view, path),
  FOREIGN KEY (family, key) REFERENCES vectors(family, key)
);
CREATE INDEX occurrences_family_key ON occurrences(family, key);`)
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

const insertFamily = `INSERT INTO families VALUES (?, ?) ON CONFLICT DO NOTHING`

// SaveVectors keeps calculated vectors before any view refers to them.
func (c *Catalog) SaveVectors(ctx context.Context, contract semantic.Contract, vectors []semantic.Vector) error {
	data, err := json.Marshal(contract)
	if err != nil {
		return err
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := contract.ID()
	if _, err := tx.ExecContext(ctx, insertFamily, id, data); err != nil {
		return err
	}
	for _, vector := range vectors {
		if _, err := tx.ExecContext(ctx, `INSERT INTO vectors VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, id, vector.Key[:], encodeVector(vector.Values)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// SaveBase writes the first base for a contract in one transaction.
func (c *Catalog) SaveBase(ctx context.Context, base Base, result semantic.Result) error {
	contract, err := json.Marshal(base.Contract)
	if err != nil {
		return err
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := base.Contract.ID()
	if _, err := tx.ExecContext(ctx, insertFamily, id, contract); err != nil {
		return err
	}
	if err := insertView(ctx, tx, id, "", base.View); err != nil {
		return err
	}
	for _, file := range base.Files {
		if _, err := tx.ExecContext(ctx, `INSERT INTO files VALUES (?, ?, ?, ?)`, id, "", file.Path, file.Digest); err != nil {
			return err
		}
	}
	if err := insertResult(ctx, tx, id, "", result); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveDelta publishes a named view containing only changed paths.
func (c *Catalog) SaveDelta(ctx context.Context, name string, retention Retention, delta Delta, result semantic.Result) error {
	if name == "" {
		return fmt.Errorf("delta name is empty")
	}
	if retention.Owner == nil && retention.CacheAt == nil {
		return fmt.Errorf("delta requires a retention basis")
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := delta.Contract.ID()
	if err := insertView(ctx, tx, id, name, delta.View); err != nil {
		return err
	}
	if retention.Owner != nil {
		if _, err := tx.ExecContext(ctx, `INSERT INTO view_owners VALUES (?, ?, ?)`, id, name, *retention.Owner); err != nil {
			return err
		}
	}
	if retention.CacheAt != nil {
		if err := keepCache(ctx, tx, id, name, *retention.CacheAt); err != nil {
			return err
		}
	}
	for _, change := range delta.Changes {
		var digest any = change.Digest
		if change.Deleted {
			digest = nil
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO files VALUES (?, ?, ?, ?)`, id, name, change.Path, digest); err != nil {
			return err
		}
	}
	if err := insertResult(ctx, tx, id, name, result); err != nil {
		return err
	}
	return tx.Commit()
}

// AddOwner attaches an owner to an existing named view.
func (c *Catalog) AddOwner(ctx context.Context, familyID, name, owner string) error {
	if name == "" {
		return fmt.Errorf("delta name is empty")
	}
	_, err := c.db.ExecContext(ctx, `INSERT INTO view_owners VALUES (?, ?, ?) ON CONFLICT DO NOTHING`, familyID, name, owner)
	return err
}

// KeepCache retains a named view or records its latest independent use.
func (c *Catalog) KeepCache(ctx context.Context, familyID, name string, usedAt time.Time) error {
	if name == "" {
		return fmt.Errorf("delta name is empty")
	}
	return keepCache(ctx, c.db, familyID, name, usedAt)
}

func keepCache(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, familyID, name string, usedAt time.Time) error {
	result, err := db.ExecContext(ctx, `INSERT INTO view_cache
SELECT family, name, ?, ? FROM views WHERE family = ? AND name = ?
ON CONFLICT (family, view) DO UPDATE SET used_seconds = excluded.used_seconds, used_nanos = excluded.used_nanos`,
		usedAt.Unix(), usedAt.Nanosecond(), familyID, name)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// Maintenance lists all views and their retention and physical occurrence counts.
func (c *Catalog) Maintenance(ctx context.Context, boundary time.Time) ([]MaintenanceView, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT v.family, v.name, v.version, c.used_seconds, c.used_nanos,
 COALESCE((c.used_seconds, c.used_nanos) <= (?, ?), 0), COALESCE(n.count, 0), o.owner
FROM views v
LEFT JOIN view_cache c ON c.family = v.family AND c.view = v.name
LEFT JOIN (SELECT family, view, count(*) AS count FROM occurrences GROUP BY family, view) n
 ON n.family = v.family AND n.view = v.name
LEFT JOIN view_owners o ON o.family = v.family AND o.view = v.name
ORDER BY v.family, v.name, o.owner`,
		boundary.Unix(), boundary.Nanosecond())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var views []MaintenanceView
	for rows.Next() {
		var entry MaintenanceView
		var seconds, nanos sql.NullInt64
		var owner sql.NullString
		if err := rows.Scan(&entry.FamilyID, &entry.Name, &entry.Version, &seconds, &nanos,
			&entry.CacheExpired, &entry.Occurrences, &owner); err != nil {
			return nil, err
		}
		if len(views) == 0 || views[len(views)-1].FamilyID != entry.FamilyID || views[len(views)-1].Name != entry.Name {
			if seconds.Valid {
				usedAt := time.Unix(seconds.Int64, nanos.Int64).UTC()
				entry.CacheAt = &usedAt
			}
			views = append(views, entry)
		}
		if owner.Valid {
			last := &views[len(views)-1]
			last.Owners = append(last.Owners, owner.String)
		}
	}
	return views, rows.Err()
}

// RemoveCache removes only the cache basis for a named view.
func (c *Catalog) RemoveCache(ctx context.Context, familyID, name string) error {
	return c.removeBasis(ctx, familyID, name, "", true)
}

// RemoveOwner removes only the specified owner from a named view.
func (c *Catalog) RemoveOwner(ctx context.Context, familyID, name, owner string) error {
	return c.removeBasis(ctx, familyID, name, owner, false)
}

func (c *Catalog) removeBasis(ctx context.Context, familyID, name, owner string, cache bool) error {
	if name == "" {
		return fmt.Errorf("delta name is empty")
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var removed sql.Result
	if cache {
		removed, err = tx.ExecContext(ctx, `DELETE FROM view_cache WHERE family = ? AND view = ?`, familyID, name)
	} else {
		removed, err = tx.ExecContext(ctx, `DELETE FROM view_owners WHERE family = ? AND view = ? AND owner = ?`, familyID, name, owner)
	}
	if err != nil {
		return err
	}
	n, err := removed.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	var remaining bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM view_owners WHERE family = ?1 AND view = ?2)
OR EXISTS(SELECT 1 FROM view_cache WHERE family = ?1 AND view = ?2)`, familyID, name).Scan(&remaining); err != nil {
		return err
	}
	if !remaining {
		if err := deleteView(ctx, tx, familyID, name); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func deleteView(ctx context.Context, tx *sql.Tx, familyID, name string) error {
	keys := make(map[semantic.Key]struct{})
	rows, err := tx.QueryContext(ctx, `SELECT key FROM occurrences WHERE family = ? AND view = ?`, familyID, name)
	if err != nil {
		return err
	}
	if err := collectKeys(rows, keys); err != nil {
		return err
	}
	for _, query := range []string{
		`DELETE FROM occurrences WHERE family = ? AND view = ?`,
		`DELETE FROM files WHERE family = ? AND view = ?`,
		`DELETE FROM views WHERE family = ? AND name = ?`,
	} {
		if _, err := tx.ExecContext(ctx, query, familyID, name); err != nil {
			return err
		}
	}
	if err := releaseKeys(ctx, tx, familyID, keys); err != nil {
		return err
	}
	return nil
}

// AdvanceDelta updates only the supplied paths in an existing named view.
func (c *Catalog) AdvanceDelta(ctx context.Context, name string, view View, changes []Change, result semantic.Result) error {
	if name == "" {
		return fmt.Errorf("delta name is empty")
	}
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := view.Contract.ID()
	updated, err := tx.ExecContext(ctx, `UPDATE views SET version = ?, policy_digest = ?, content_digest = ?, worktree_paths = ?
 WHERE family = ? AND name = ?`, view.Version, view.PolicyDigest, view.ContentDigest, []byte(strings.Join(view.WorktreePaths, "\x00")), id, name)
	if err != nil {
		return err
	}
	if n, err := updated.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return sql.ErrNoRows
	}
	keys := make(map[semantic.Key]struct{})
	inherited := make(map[string]bool)
	for _, change := range changes {
		rows, err := tx.QueryContext(ctx, `SELECT key FROM occurrences WHERE family = ? AND view = ? AND path = ?`, id, name, change.Path)
		if err != nil {
			return err
		}
		if err := collectKeys(rows, keys); err != nil {
			return err
		}
		if err := deletePath(ctx, tx, id, name, change.Path); err != nil {
			return err
		}
		var base sql.NullString
		err = tx.QueryRowContext(ctx, `SELECT digest FROM files WHERE family = ? AND view = '' AND path = ?`, id, change.Path).Scan(&base)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		next := sql.NullString{String: change.Digest, Valid: !change.Deleted}
		if !next.Valid {
			next.String = ""
		}
		if base == next {
			inherited[change.Path] = true
			continue
		}
		var digest any
		if next.Valid {
			digest = next.String
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO files VALUES (?, ?, ?, ?)`, id, name, change.Path, digest); err != nil {
			return err
		}
	}
	var occurrences []semantic.Occurrence
	for _, occurrence := range result.Occurrences {
		if !inherited[occurrence.Path] {
			occurrences = append(occurrences, occurrence)
		}
	}
	result.Occurrences = occurrences
	if err := insertResult(ctx, tx, id, name, result); err != nil {
		return err
	}
	if err := releaseKeys(ctx, tx, id, keys); err != nil {
		return err
	}
	return tx.Commit()
}

// AdvanceBase publishes changed paths while preserving each named view.
func (c *Catalog) AdvanceBase(ctx context.Context, base View, changes []Change, result semantic.Result) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := base.Contract.ID()
	updated, err := tx.ExecContext(ctx, `UPDATE views SET version = ?, policy_digest = ?, content_digest = ?
WHERE family = ? AND name = ''`, base.Version, base.PolicyDigest, base.ContentDigest, id)
	if err != nil {
		return err
	}
	if n, err := updated.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return sql.ErrNoRows
	}

	keys := make(map[semantic.Key]struct{})
	for _, change := range changes {
		rows, err := tx.QueryContext(ctx, `SELECT o.key FROM views v CROSS JOIN occurrences o
ON o.family = v.family AND o.view = v.name AND o.path = ? WHERE v.family = ?`, change.Path, id)
		if err != nil {
			return err
		}
		if err := collectKeys(rows, keys); err != nil {
			return err
		}

		type previous struct {
			name     string
			hasDelta bool
			delta    sql.NullString
			base     sql.NullString
		}
		rows, err = tx.QueryContext(ctx, `SELECT v.name, d.path IS NOT NULL, d.digest, b.digest
FROM views v
LEFT JOIN files d ON d.family = v.family AND d.view = v.name AND d.path = ?
LEFT JOIN files b ON b.family = v.family AND b.view = '' AND b.path = ?
WHERE v.family = ? AND v.name != ''`, change.Path, change.Path, id)
		if err != nil {
			return err
		}
		var views []previous
		for rows.Next() {
			var v previous
			if err := rows.Scan(&v.name, &v.hasDelta, &v.delta, &v.base); err != nil {
				rows.Close()
				return err
			}
			views = append(views, v)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		next := sql.NullString{String: change.Digest, Valid: !change.Deleted}
		if !next.Valid {
			next.String = ""
		}
		for _, v := range views {
			if v.hasDelta && v.delta == next {
				if err := deletePath(ctx, tx, id, v.name, change.Path); err != nil {
					return err
				}
			} else if !v.hasDelta && v.base != next {
				var digest any
				if v.base.Valid {
					digest = v.base.String
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO files VALUES (?, ?, ?, ?)`, id, v.name, change.Path, digest); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO occurrences
SELECT family, ?, path, ordinal, start_line, end_line, text, language, kind, scope, key
FROM occurrences WHERE family = ? AND view = '' AND path = ?`, v.name, id, change.Path); err != nil {
					return err
				}
			}
		}
		if err := deletePath(ctx, tx, id, "", change.Path); err != nil {
			return err
		}
		if !change.Deleted {
			if _, err := tx.ExecContext(ctx, `INSERT INTO files VALUES (?, '', ?, ?)`, id, change.Path, change.Digest); err != nil {
				return err
			}
		}
	}
	if err := insertResult(ctx, tx, id, "", result); err != nil {
		return err
	}
	if err := releaseKeys(ctx, tx, id, keys); err != nil {
		return err
	}
	return tx.Commit()
}

func deletePath(ctx context.Context, tx *sql.Tx, id, name, path string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM occurrences WHERE family = ? AND view = ? AND path = ?`, id, name, path); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM files WHERE family = ? AND view = ? AND path = ?`, id, name, path)
	return err
}

func collectKeys(rows *sql.Rows, keys map[semantic.Key]struct{}) error {
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		var key semantic.Key
		copy(key[:], raw)
		keys[key] = struct{}{}
	}
	return rows.Err()
}

func releaseKeys(ctx context.Context, tx *sql.Tx, id string, keys map[semantic.Key]struct{}) error {
	for key := range keys {
		if _, err := tx.ExecContext(ctx, `DELETE FROM vectors WHERE family = ? AND key = ?
AND NOT EXISTS (SELECT 1 FROM occurrences WHERE family = ? AND key = ?)`, id, key[:], id, key[:]); err != nil {
			return err
		}
	}
	return nil
}

func insertView(ctx context.Context, tx *sql.Tx, id, name string, view View) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO views VALUES (?, ?, ?, ?, ?, ?)`,
		id, name, view.Version, view.PolicyDigest, view.ContentDigest, []byte(strings.Join(view.WorktreePaths, "\x00")))
	return err
}

func insertResult(ctx context.Context, tx *sql.Tx, id, name string, result semantic.Result) error {
	for _, vector := range result.NewVectors {
		if _, err := tx.ExecContext(ctx, `INSERT INTO vectors VALUES (?, ?, ?)`, id, vector.Key[:], encodeVector(vector.Values)); err != nil {
			return err
		}
	}
	ordinals := make(map[string]int)
	for _, o := range result.Occurrences {
		_, err := tx.ExecContext(ctx, `INSERT INTO occurrences VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, name, o.Path, ordinals[o.Path], o.StartLine, o.EndLine, o.Text, o.Language, o.Kind, o.Scope, o.Key[:])
		if err != nil {
			return err
		}
		ordinals[o.Path]++
	}
	return nil
}

func encodeVector(values []float32) []byte {
	data := make([]byte, 4*len(values))
	for i, v := range values {
		binary.LittleEndian.PutUint32(data[i*4:], math.Float32bits(v))
	}
	return data
}

// View returns metadata for the selected view, or sql.ErrNoRows if it is unknown.
func (c *Catalog) View(ctx context.Context, contract semantic.Contract, name string) (View, error) {
	data, err := json.Marshal(contract)
	if err != nil {
		return View{}, err
	}
	view := View{Contract: contract}
	var paths []byte
	err = c.db.QueryRowContext(ctx, `SELECT f.id, v.version, v.policy_digest, v.content_digest, v.worktree_paths
 FROM families f JOIN views v ON v.family = f.id WHERE f.contract = ? AND v.name = ?`, data, name).
		Scan(&view.FamilyID, &view.Version, &view.PolicyDigest, &view.ContentDigest, &paths)
	if err != nil {
		return View{}, err
	}
	if len(paths) != 0 {
		view.WorktreePaths = strings.Split(string(paths), "\x00")
	}
	return view, nil
}

func (c *Catalog) requireView(ctx context.Context, familyID, name string) error {
	var exists int
	return c.db.QueryRowContext(ctx, `SELECT 1 FROM views WHERE family = ? AND name = ?`, familyID, name).Scan(&exists)
}

// FileDigest returns the visible digest for one path in a known view.
func (c *Catalog) FileDigest(ctx context.Context, familyID, name, path string) (string, bool, error) {
	var digest sql.NullString
	err := c.db.QueryRowContext(ctx, `SELECT digest FROM files
WHERE family = ?1 AND path = ?3 AND view IN (?2, '')
ORDER BY view = ?2 DESC LIMIT 1`, familyID, name, path).Scan(&digest)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return digest.String, digest.Valid, nil
}

// Files returns the visible files in path order.
func (c *Catalog) Files(ctx context.Context, familyID, name string) ([]File, error) {
	if err := c.requireView(ctx, familyID, name); err != nil {
		return nil, err
	}
	rows, err := c.db.QueryContext(ctx, `SELECT path, digest FROM files f
WHERE family = ? AND ((view = ? AND digest IS NOT NULL) OR
(view = '' AND ? != '' AND NOT EXISTS
 (SELECT 1 FROM files d WHERE d.family = f.family AND d.view = ? AND d.path = f.path)))
ORDER BY path`, familyID, name, name, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []File
	for rows.Next() {
		var f File
		if err := rows.Scan(&f.Path, &f.Digest); err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, rows.Err()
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
func (c *Catalog) Walk(ctx context.Context, familyID, name string, visit func(semantic.Occurrence, []float32) error) error {
	if err := c.requireView(ctx, familyID, name); err != nil {
		return err
	}
	selectRows := `SELECT o.path, o.ordinal, o.start_line, o.end_line, o.text,
o.language, o.kind, o.scope, o.key, v.value FROM occurrences o
JOIN vectors v ON v.family = o.family AND v.key = o.key `
	rows, err := c.db.QueryContext(ctx, selectRows+`WHERE o.family = ?1 AND o.view = ?2
UNION ALL
`+selectRows+`WHERE o.family = ?1 AND o.view = '' AND ?2 != '' AND NOT EXISTS
 (SELECT 1 FROM files d WHERE d.family = o.family AND d.view = ?2 AND d.path = o.path)
ORDER BY 1, 2`, familyID, name)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var o semantic.Occurrence
		var key, value []byte
		var ordinal int
		if err := rows.Scan(&o.Path, &ordinal, &o.StartLine, &o.EndLine, &o.Text, &o.Language, &o.Kind, &o.Scope, &key, &value); err != nil {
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
