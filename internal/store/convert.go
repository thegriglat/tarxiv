package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// unix converts t to unix seconds; the zero time maps to 0.
func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

// fromUnix is the inverse of unix; results are in UTC.
func fromUnix(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(v, 0).UTC()
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// jsonStrings encodes a string slice, never producing "null".
func jsonStrings(v []string) string {
	if v == nil {
		v = []string{}
	}
	b, _ := json.Marshal(v) // []string always marshals
	return string(b)
}

func parseStrings(s string) ([]string, error) {
	var v []string
	if s == "" {
		return nil, nil
	}
	err := json.Unmarshal([]byte(s), &v)
	return v, err
}

func isNoRows(err error) bool { return errors.Is(err, sql.ErrNoRows) }
