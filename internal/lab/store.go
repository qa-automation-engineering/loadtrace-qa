package lab

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	result := &Store{db: db}
	if err = result.initialise(); err != nil {
		db.Close()
		return nil, err
	}
	return result, nil
}

func (s *Store) initialise() error {
	if _, err := s.db.Exec("PRAGMA journal_mode=WAL; PRAGMA busy_timeout=5000;"); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err = tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > 1 {
		return errors.New("database requires a newer LoadTrace QA version")
	}
	if version == 0 {
		_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS scenarios (id TEXT PRIMARY KEY, payload BLOB NOT NULL);
			CREATE TABLE IF NOT EXISTS runs (id TEXT PRIMARY KEY, created TEXT NOT NULL, state TEXT NOT NULL, idem TEXT UNIQUE, payload BLOB NOT NULL);
			CREATE INDEX IF NOT EXISTS runs_created ON runs(created DESC);
			CREATE INDEX IF NOT EXISTS runs_state ON runs(state);
			PRAGMA user_version=1;`)
		if err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	return s.recoverRuns()
}

func (s *Store) recoverRuns() error {
	rows, err := s.db.Query("SELECT payload FROM runs WHERE state IN ('queued','running')")
	if err != nil {
		return err
	}
	defer rows.Close()
	var unfinished []Run
	for rows.Next() {
		var data []byte
		var r Run
		if err = rows.Scan(&data); err != nil {
			return err
		}
		if err = json.Unmarshal(data, &r); err != nil {
			return err
		}
		unfinished = append(unfinished, r)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, r := range unfinished {
		now := time.Now().UTC()
		r.State, r.Error, r.Ended = "interrupted", "service restarted before completion", &now
		if err = s.update(r); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) PutScenario(sc Scenario) error {
	data, err := json.Marshal(sc)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT OR IGNORE INTO scenarios(id,payload) VALUES(?,?)", sc.ID, data)
	return err
}
func (s *Store) Scenario(id string) (Scenario, error) {
	var sc Scenario
	var data []byte
	err := s.db.QueryRow("SELECT payload FROM scenarios WHERE id=?", id).Scan(&data)
	if err != nil {
		return sc, err
	}
	err = json.Unmarshal(data, &sc)
	return sc, err
}

func (s *Store) insert(r Run, key string) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	var idem any
	if key != "" {
		idem = key
	}
	_, err = s.db.Exec("INSERT INTO runs(id,created,state,idem,payload) VALUES(?,?,?,?,?)", r.ID, r.Created.Format(time.RFC3339Nano), r.State, idem, data)
	return err
}

func (s *Store) update(r Run) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("UPDATE runs SET state=?,payload=? WHERE id=?", r.State, data, r.ID)
	return err
}

func (s *Store) lookup(query, key string) (Run, error) {
	var r Run
	var data []byte
	err := s.db.QueryRow(query, key).Scan(&data)
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(data, &r)
	return r, err
}

func (s *Store) Run(id string) (Run, error) {
	return s.lookup("SELECT payload FROM runs WHERE id=?", id)
}

func (s *Store) Runs() ([]Run, error) {
	rows, err := s.db.Query("SELECT payload FROM runs ORDER BY created DESC LIMIT 50")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Run{}
	for rows.Next() {
		var r Run
		var data []byte
		if err = rows.Scan(&data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &r); err != nil {
			return nil, err
		}
		r.Operations, r.Windows, r.Observations, r.Findings = nil, nil, nil, nil
		result = append(result, r)
	}
	return result, rows.Err()
}
