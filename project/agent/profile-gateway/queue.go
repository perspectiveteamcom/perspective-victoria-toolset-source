package main

import (
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

type queue struct{ *sql.DB }

const (
	queueProfilesLimit = 1000
	queueBytesLimit    = 48 * 1024 * 1024
)

type entry struct {
	id    int64
	query string
	body  []byte
}

func openQueue(dir string) (*queue, error) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	path, err := filepath.Abs(filepath.Join(dir, "profiles.sqlite3"))
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(100)&_pragma=max_page_count(16384)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec("CREATE TABLE IF NOT EXISTS queue (id INTEGER PRIMARY KEY, created REAL, query TEXT, body BLOB)")
	if err != nil {
		db.Close()
		return nil, err
	}
	return &queue{db}, nil
}
func seconds() float64 { return float64(time.Now().UnixNano()) / 1e9 }

// Apply both limits in the insert statement so simultaneous writers share one decision.
func (q *queue) push(query string, body []byte) error {
	res, err := q.Exec(`INSERT INTO queue(created,query,body)
 SELECT ?,?,? WHERE (SELECT COUNT(*) < ? AND COALESCE(SUM(LENGTH(body)),0)+? <= ? FROM queue)`,
		seconds(), query, body, queueProfilesLimit, len(body), queueBytesLimit)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return errors.New("queue is full")
	}
	return err
}
func (q *queue) next() (entry, error) {
	var e entry
	if _, err := q.Exec("DELETE FROM queue WHERE created < ?", seconds()-6*86400); err != nil {
		return e, err
	}
	err := q.QueryRow("SELECT id,query,body FROM queue ORDER BY id LIMIT 1").Scan(&e.id, &e.query, &e.body)
	return e, err
}
func (q *queue) stats() (count, size int64, age float64, err error) {
	var oldest sql.NullFloat64
	err = q.QueryRow("SELECT COUNT(*),COALESCE(SUM(LENGTH(body)),0),MIN(created) FROM queue").Scan(&count, &size, &oldest)
	if oldest.Valid {
		age = max(0, seconds()-oldest.Float64)
	}
	return
}
