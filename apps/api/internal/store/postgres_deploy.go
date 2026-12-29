package store

// PostgreSQL git-deploy records (audit #13): deployments, git config
// updates, degraded status reason.

import (
	"database/sql"
	"encoding/json"
)

func (s *PostgresStore) CreateDeployment(d Deployment) error {
	_, err := s.db.Exec(`INSERT INTO deployments(id,server_id,status,commit_sha,log,error,started_at,finished_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
		d.ID, d.ServerID, d.Status, d.CommitSHA, d.Log, d.Error, d.StartedAt, d.FinishedAt)
	return err
}

func (s *PostgresStore) UpdateDeployment(d Deployment) error {
	res, err := s.db.Exec(`UPDATE deployments SET status=$2,commit_sha=$3,log=$4,error=$5,finished_at=$6
		WHERE id=$1`, d.ID, d.Status, d.CommitSHA, d.Log, d.Error, d.FinishedAt)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) ListDeployments(serverID string, limit int) []Deployment {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.Query(`SELECT id::text,server_id::text,status,commit_sha,log,error,started_at,finished_at
		FROM deployments WHERE server_id=$1 ORDER BY started_at DESC LIMIT $2`, serverID, limit)
	if err != nil {
		s.logErr("ListDeployments", err)
		return nil
	}
	defer rows.Close()
	out := []Deployment{}
	for rows.Next() {
		var d Deployment
		var finished sql.NullTime
		if err := rows.Scan(&d.ID, &d.ServerID, &d.Status, &d.CommitSHA, &d.Log,
			&d.Error, &d.StartedAt, &finished); err == nil {
			if finished.Valid {
				d.FinishedAt = &finished.Time
			}
			out = append(out, d)
		}
	}
	if err := rows.Err(); err != nil {
		s.logErr("ListDeployments", err)
	}
	return out
}

func (s *PostgresStore) UpdateServerGit(srv Server) error {
	envJSON, _ := json.Marshal(srv.Env)
	stackJSON, _ := json.Marshal(srv.Stack)
	res, err := s.db.Exec(`UPDATE servers SET git_repo_url=$2,git_branch=$3,git_build_command=$4,
		git_start_command=$5,git_port=$6,stack=$7,env=$8,git_token_enc=$9,updated_at=now() WHERE id=$1`,
		srv.ID, srv.GitRepoURL, srv.GitBranch, srv.GitBuildCommand,
		srv.GitStartCommand, srv.GitPort, stackJSON, envJSON, srv.GitTokenEnc)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) SetServerStatus(serverID, status, reason string) error {
	res, err := s.db.Exec(`UPDATE servers SET status=$2,status_reason=$3,updated_at=now() WHERE id=$1`,
		serverID, status, reason)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
