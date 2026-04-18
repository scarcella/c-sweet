package main

import (
	"database/sql"
	"encoding/json"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
PRAGMA journal_mode=WAL;
PRAGMA busy_timeout=5000;

CREATE TABLE IF NOT EXISTS agents (
    id            TEXT PRIMARY KEY,
    name          TEXT NOT NULL,
    task          TEXT,
    command       TEXT NOT NULL,
    source        TEXT NOT NULL DEFAULT 'managed',
    cwd           TEXT NOT NULL,
    pid           INTEGER NOT NULL,
    state         TEXT NOT NULL DEFAULT 'starting',
    summary       TEXT,
    detail        TEXT,
    blocker       TEXT,
    progress      TEXT,
    changed_files TEXT,
    heartbeat_at  TEXT NOT NULL,
    started_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL,
    ended_at      TEXT
);

CREATE TABLE IF NOT EXISTS events (
    id        INTEGER PRIMARY KEY AUTOINCREMENT,
    agent_id  TEXT NOT NULL,
    time      TEXT NOT NULL,
    kind      TEXT NOT NULL,
    data      TEXT
);

CREATE INDEX IF NOT EXISTS idx_events_agent ON events(agent_id, time);
`

type Agent struct {
	ID           string
	Name         string
	Task         string
	Command      string
	Source       string
	CWD          string
	PID          int
	State        string
	Summary      string
	Detail       string
	Blocker      string
	Progress     string
	ChangedFiles []string
	HeartbeatAt  time.Time
	StartedAt    time.Time
	UpdatedAt    time.Time
	EndedAt      *time.Time
}

func openStore() (*sql.DB, error) {
	dbPath, err := storePath()
	if err != nil {
		return nil, err
	}
	if err := ensureParentDir(dbPath); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	if err := ensureAgentSourceColumn(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func insertAgent(db *sql.DB, a *Agent) error {
	now := time.Now().UTC().Format(time.RFC3339)
	startedAt := a.StartedAt.UTC()
	if a.StartedAt.IsZero() {
		startedAt = time.Now().UTC()
	}
	source := a.Source
	if source == "" {
		source = "managed"
	}
	_, err := db.Exec(`
		INSERT OR IGNORE INTO agents (id, name, task, command, source, cwd, pid, state, heartbeat_at, started_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		a.ID, a.Name, a.Task, a.Command, source, a.CWD, a.PID, a.State, now, startedAt.Format(time.RFC3339), now,
	)
	return err
}

func updateAgentSummary(db *sql.DB, id string, state, summary, detail, blocker, progress string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := db.Exec(`
		UPDATE agents SET state=?, summary=?, detail=?, blocker=?, progress=?, updated_at=?
		WHERE id=?`,
		state, summary, detail, blocker, progress, now, id,
	)
	return err
}

func updateAgentHeartbeat(db *sql.DB, id string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := db.Exec(`UPDATE agents SET heartbeat_at=? WHERE id=?`, now, id)
	return err
}

func updateAgentState(db *sql.DB, id, state string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := db.Exec(`UPDATE agents SET state=?, updated_at=? WHERE id=?`, state, now, id)
	return err
}

func updateAgentEnded(db *sql.DB, id, state string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := db.Exec(`UPDATE agents SET state=?, ended_at=?, updated_at=? WHERE id=?`, state, now, now, id)
	return err
}

func updateAgentFiles(db *sql.DB, id string, files []string) error {
	data, _ := json.Marshal(files)
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := db.Exec(`UPDATE agents SET changed_files=?, updated_at=? WHERE id=?`, string(data), now, id)
	return err
}

func listAgents(db *sql.DB) ([]Agent, error) {
	rows, err := db.Query(`
		SELECT id, name, COALESCE(task,''), command, COALESCE(source,'managed'), cwd, pid, state,
		       COALESCE(summary,''), COALESCE(detail,''), COALESCE(blocker,''),
		       COALESCE(progress,''), COALESCE(changed_files,'[]'),
		       heartbeat_at, started_at, updated_at, ended_at
		FROM agents ORDER BY started_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var agents []Agent
	for rows.Next() {
		var a Agent
		var filesJSON string
		var heartbeat, started, updated string
		var ended sql.NullString
		err := rows.Scan(
			&a.ID, &a.Name, &a.Task, &a.Command, &a.Source, &a.CWD, &a.PID, &a.State,
			&a.Summary, &a.Detail, &a.Blocker, &a.Progress, &filesJSON,
			&heartbeat, &started, &updated, &ended,
		)
		if err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(filesJSON), &a.ChangedFiles)
		a.HeartbeatAt, _ = time.Parse(time.RFC3339, heartbeat)
		a.StartedAt, _ = time.Parse(time.RFC3339, started)
		a.UpdatedAt, _ = time.Parse(time.RFC3339, updated)
		if ended.Valid {
			t, _ := time.Parse(time.RFC3339, ended.String)
			a.EndedAt = &t
		}
		agents = append(agents, a)
	}
	return agents, rows.Err()
}

func getAgent(db *sql.DB, id string) (*Agent, error) {
	agents, err := listAgents(db)
	if err != nil {
		return nil, err
	}
	for _, a := range agents {
		if a.ID == id {
			return &a, nil
		}
	}
	return nil, sql.ErrNoRows
}

func insertEvent(db *sql.DB, agentID, kind, data string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	_, err := db.Exec(`INSERT INTO events (agent_id, time, kind, data) VALUES (?, ?, ?, ?)`,
		agentID, now, kind, data,
	)
	return err
}

func getRecentEvents(db *sql.DB, agentID string, limit int) ([]Event, error) {
	rows, err := db.Query(`
		SELECT id, agent_id, time, kind, COALESCE(data,'')
		FROM events WHERE agent_id=? ORDER BY time DESC LIMIT ?`,
		agentID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var events []Event
	for rows.Next() {
		var e Event
		var t string
		err := rows.Scan(&e.ID, &e.AgentID, &t, &e.Kind, &e.Data)
		if err != nil {
			return nil, err
		}
		e.Time, _ = time.Parse(time.RFC3339, t)
		events = append(events, e)
	}
	return events, rows.Err()
}

func getLatestEventByKind(db *sql.DB, agentID, kind string) (*Event, error) {
	row := db.QueryRow(`
		SELECT id, agent_id, time, kind, COALESCE(data,'')
		FROM events
		WHERE agent_id=? AND kind=?
		ORDER BY time DESC
		LIMIT 1`,
		agentID, kind,
	)

	var e Event
	var t string
	if err := row.Scan(&e.ID, &e.AgentID, &t, &e.Kind, &e.Data); err != nil {
		return nil, err
	}
	e.Time, _ = time.Parse(time.RFC3339, t)
	return &e, nil
}

func ensureAgentSourceColumn(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(agents)`)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var (
			cid        int
			name       string
			dataType   string
			notNull    int
			defaultV   sql.NullString
			primaryKey int
		)
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultV, &primaryKey); err != nil {
			return err
		}
		if name == "source" {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	_, err = db.Exec(`ALTER TABLE agents ADD COLUMN source TEXT NOT NULL DEFAULT 'managed'`)
	return err
}

type Event struct {
	ID      int
	AgentID string
	Time    time.Time
	Kind    string
	Data    string
}
