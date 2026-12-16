package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"sort"

	"github.com/thegriglat/tarxiv/internal/model"
)

// Tag errors returned by RenameTag (wrapped).
var (
	// ErrInvalidTag means a tag name is not kebab-case.
	ErrInvalidTag = errors.New("tag must be kebab-case")
	// ErrTagRejected means the target of a rename was rejected; accept it first.
	ErrTagRejected = errors.New("tag is rejected")
)

// tagRe is the kebab-case rule for tags (same as config feed tags).
var tagRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ValidTag reports whether name is a kebab-case tag.
func ValidTag(name string) bool { return tagRe.MatchString(name) }

// TagStat is one row of the tags view: a suggested tag or a dictionary entry.
type TagStat struct {
	Name    string
	State   model.TagState // TagPending = suggested, no decision yet
	AliasOf string         // canonical tag if Name is an alias
	// Count is the number of papers the tag applies to. For a canonical
	// accepted tag it counts distinct papers carrying it directly or through
	// any of its aliases; for pending, rejected and alias tags it counts the
	// papers it was suggested for.
	Count int
	// RecentTitles are titles of up to three most recently published papers
	// the tag (raw name, not resolved) was suggested for.
	RecentTitles []string
}

// recentTitlesN is the number of RecentTitles per tag.
const recentTitlesN = 3

// TagStats returns every suggested tag and every dictionary entry with
// counts and recent titles, in view order: pending by count desc, then
// accepted and aliases by name, then rejected by name. Constant number of
// queries regardless of library size.
func (s *Store) TagStats(ctx context.Context) ([]TagStat, error) {
	stats := make(map[string]*TagStat)
	get := func(name string) *TagStat {
		st, ok := stats[name]
		if !ok {
			st = &TagStat{Name: name}
			stats[name] = st
		}
		return st
	}

	// Dictionary.
	rows, err := s.db.QueryContext(ctx, `SELECT name, state, coalesce(alias_of, '') FROM tags`)
	if err != nil {
		return nil, fmt.Errorf("tag stats: %w", err)
	}
	err = eachRow(rows, func(r *sql.Rows) error {
		var name, state, alias string
		if err := r.Scan(&name, &state, &alias); err != nil {
			return err
		}
		st := get(name)
		st.State, st.AliasOf = model.TagState(state), alias
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("tag stats: %w", err)
	}

	// Raw suggestion counts and resolved counts of canonical accepted tags.
	rows, err = s.db.QueryContext(ctx, `
		SELECT tag, count(*), 0 FROM tag_suggestions GROUP BY tag
		UNION ALL
		SELECT coalesce(t.alias_of, t.name), count(DISTINCT ts.paper_id), 1
		FROM tag_suggestions ts JOIN tags t ON t.name = ts.tag AND t.state = 'accepted'
		GROUP BY 1`)
	if err != nil {
		return nil, fmt.Errorf("tag stats: %w", err)
	}
	resolved := make(map[string]int)
	err = eachRow(rows, func(r *sql.Rows) error {
		var (
			name  string
			n     int
			isRes bool
		)
		if err := r.Scan(&name, &n, &isRes); err != nil {
			return err
		}
		if isRes {
			resolved[name] = n
		} else {
			get(name).Count = n
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("tag stats: %w", err)
	}
	for name, n := range resolved {
		if st := get(name); st.State == model.TagAccepted && st.AliasOf == "" {
			st.Count = n
		}
	}

	// Recent titles per raw tag.
	rows, err = s.db.QueryContext(ctx, `
		SELECT tag, title FROM (
			SELECT ts.tag, p.title,
				row_number() OVER (PARTITION BY ts.tag ORDER BY p.published_at DESC, p.id DESC) AS rn
			FROM tag_suggestions ts JOIN papers p ON p.id = ts.paper_id)
		WHERE rn <= ? ORDER BY tag, rn`, recentTitlesN)
	if err != nil {
		return nil, fmt.Errorf("tag stats: %w", err)
	}
	err = eachRow(rows, func(r *sql.Rows) error {
		var name, title string
		if err := r.Scan(&name, &title); err != nil {
			return err
		}
		st := get(name)
		st.RecentTitles = append(st.RecentTitles, title)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("tag stats: %w", err)
	}

	out := make([]TagStat, 0, len(stats))
	for _, st := range stats {
		out = append(out, *st)
	}
	group := func(st TagStat) int {
		switch st.State {
		case model.TagPending:
			return 0
		case model.TagAccepted:
			return 1
		}
		return 2
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if ga, gb := group(a), group(b); ga != gb {
			return ga < gb
		}
		if a.State == model.TagPending && a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.Name < b.Name
	})
	return out, nil
}

// TagPaperCount returns the number of papers carrying the accepted tag name
// (resolved through aliases: an alias counts as its canonical tag). It is 0
// for tags that are not accepted.
func (s *Store) TagPaperCount(ctx context.Context, name string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `
		SELECT count(DISTINCT ts.paper_id) FROM tag_suggestions ts
		JOIN tags t ON t.name = ts.tag AND t.state = 'accepted'
		WHERE coalesce(t.alias_of, t.name) = (
			SELECT coalesce(alias_of, name) FROM tags WHERE name = ? AND state = 'accepted')`,
		NormalizeTag(name)).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("tag paper count %s: %w", name, err)
	}
	return n, nil
}

// CanonicalTag resolves an accepted tag or alias to its canonical name.
// ok is false if name is not an accepted tag.
func (s *Store) CanonicalTag(ctx context.Context, name string) (canonical string, ok bool, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT coalesce(alias_of, name) FROM tags WHERE name = ? AND state = 'accepted'`,
		NormalizeTag(name)).Scan(&canonical)
	switch {
	case isNoRows(err):
		return "", false, nil
	case err != nil:
		return "", false, fmt.Errorf("canonical tag %s: %w", name, err)
	}
	return canonical, true, nil
}

// RejectedTags returns rejected tags, sorted: the summarizer prompt tells
// the LLM not to suggest them.
func (s *Store) RejectedTags(ctx context.Context) ([]string, error) {
	out, err := s.queryStrings(ctx, `SELECT name FROM tags WHERE state = 'rejected' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("rejected tags: %w", err)
	}
	return out, nil
}

// AcceptedTagsByPaper returns the accepted tags (aliases resolved, sorted,
// deduplicated) of the given papers in one query. ids == nil means all
// papers. Papers without accepted tags are absent from the map.
func (s *Store) AcceptedTagsByPaper(ctx context.Context, ids []string) (map[string][]string, error) {
	q := `SELECT DISTINCT ts.paper_id, coalesce(t.alias_of, t.name) FROM tag_suggestions ts
		JOIN tags t ON t.name = ts.tag AND t.state = 'accepted'`
	var args []any
	if ids != nil {
		q += ` WHERE ts.paper_id IN (SELECT value FROM json_each(?))`
		args = append(args, jsonStrings(ids))
	}
	q += ` ORDER BY 1, 2`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("accepted tags by paper: %w", err)
	}
	out := make(map[string][]string)
	err = eachRow(rows, func(r *sql.Rows) error {
		var id, tag string
		if err := r.Scan(&id, &tag); err != nil {
			return err
		}
		out[id] = append(out[id], tag)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("accepted tags by paper: %w", err)
	}
	return out, nil
}

// RenameTag renames or merges tag from into to (key e in the tags view) and
// returns the number of papers affected (papers carrying from directly or
// through its aliases):
//   - to is an accepted tag or alias: from (and its aliases) become aliases
//     of the canonical tag of to;
//   - to is unknown: to is created as an accepted tag and from becomes its
//     alias ("accept under a new name");
//   - to is an alias of from: to becomes canonical, from its alias;
//   - to == from: from is accepted;
//   - to is rejected: ErrTagRejected; to not kebab-case: ErrInvalidTag;
//     from unknown (never suggested, not in the dictionary): ErrNotFound.
func (s *Store) RenameTag(ctx context.Context, from, to string) (int, error) {
	from, to = NormalizeTag(from), NormalizeTag(to)
	if from == "" {
		return 0, errors.New("rename tag: empty name")
	}
	if !ValidTag(to) {
		return 0, fmt.Errorf("rename tag %s -> %q: %w", from, to, ErrInvalidTag)
	}
	var affected int
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var known bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tags WHERE name = ?1)
			OR EXISTS(SELECT 1 FROM tag_suggestions WHERE tag = ?1)`, from).Scan(&known); err != nil {
			return err
		}
		if !known {
			return fmt.Errorf("tag %s: %w", from, ErrNotFound)
		}
		var toState, toAlias string
		err := tx.QueryRowContext(ctx, `SELECT state, coalesce(alias_of, '') FROM tags WHERE name = ?`, to).
			Scan(&toState, &toAlias)
		switch {
		case isNoRows(err):
		case err != nil:
			return err
		case model.TagState(toState) == model.TagRejected:
			return fmt.Errorf("tag %s: %w", to, ErrTagRejected)
		}
		canonical := to
		if toAlias != "" {
			canonical = toAlias
		}
		if err := tx.QueryRowContext(ctx, `
			SELECT count(DISTINCT paper_id) FROM tag_suggestions
			WHERE tag = ?1 OR tag IN (SELECT name FROM tags WHERE alias_of = ?1)`, from).Scan(&affected); err != nil {
			return err
		}
		if canonical == from && to != from {
			canonical = to // to is an alias of from: swap roles
		}
		type stmt struct {
			q    string
			args []any
		}
		// Canonical first: alias_of references tags(name).
		stmts := []stmt{{`INSERT INTO tags (name, state, alias_of) VALUES (?, 'accepted', NULL)
			ON CONFLICT (name) DO UPDATE SET state = 'accepted', alias_of = NULL`, []any{canonical}}}
		if canonical != from {
			stmts = append(stmts,
				stmt{`UPDATE tags SET alias_of = ?1 WHERE alias_of = ?2 AND name <> ?1`, []any{canonical, from}},
				stmt{`INSERT INTO tags (name, state, alias_of) VALUES (?, 'accepted', ?)
					ON CONFLICT (name) DO UPDATE SET state = 'accepted', alias_of = excluded.alias_of`, []any{from, canonical}})
		}
		for _, st := range stmts {
			if _, err := tx.ExecContext(ctx, st.q, st.args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("rename tag %s -> %s: %w", from, to, err)
	}
	return affected, nil
}

// eachRow calls fn for every row and closes rows.
func eachRow(rows *sql.Rows, fn func(*sql.Rows) error) error {
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
