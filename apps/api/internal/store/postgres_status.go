package store

import "time"

func (s *PostgresStore) RecordStatusCheck(c StatusCheck) error {
	_, err := s.db.Exec(`INSERT INTO status_checks
		(id,checked_at,api_ok,db_ok,agent_online_count,nodes_total,latency_ms)
		VALUES($1,$2,$3,$4,$5,$6,$7)`,
		c.ID, c.CheckedAt, c.APIOK, c.DBOK, c.AgentOnlineCount, c.NodesTotal, c.LatencyMS)
	return err
}

func (s *PostgresStore) ListStatusChecks(since time.Time) []StatusCheck {
	rows, err := s.db.Query(`SELECT id::text,checked_at,api_ok,db_ok,
		agent_online_count,nodes_total,latency_ms
		FROM status_checks WHERE checked_at>=$1 ORDER BY checked_at ASC`, since)
	if err != nil {
		s.logErr("ListStatusChecks", err)
		return nil
	}
	defer rows.Close()
	out := []StatusCheck{}
	for rows.Next() {
		var c StatusCheck
		if err := rows.Scan(&c.ID, &c.CheckedAt, &c.APIOK, &c.DBOK,
			&c.AgentOnlineCount, &c.NodesTotal, &c.LatencyMS); err == nil {
			out = append(out, c)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListStatusChecks", err)
	}
	return out
}

func (s *PostgresStore) PruneStatusChecks(before time.Time) {
	if _, err := s.db.Exec(`DELETE FROM status_checks WHERE checked_at<$1`, before); err != nil {
		s.logErr("PruneStatusChecks", err)
	}
}
