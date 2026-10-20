package gotmuxcc

import (
	"strconv"
)

func (q *query) serverVars() *query {
	return q.vars(
		varPid,
		varSocketPath,
		varStartTime,
		varUid,
		varUser,
		varVersion,
	)
}

func (q queryResult) toServer(t *Tmux) *Server {
	pid, _ := strconv.Atoi(q.get(varPid))
	return &Server{
		Pid:       int32(pid),
		Socket:    newSocket(q.get(varSocketPath)),
		StartTime: q.get(varStartTime),
		Uid:       q.get(varUid),
		User:      q.get(varUser),
		Version:   q.get(varVersion),
		tmux:      t,
	}
}

// GetServerInformation retrieves tmux server details.
func (t *Tmux) GetServerInformation() (*Server, error) {
	output, err := t.query().
		cmd("display-message").
		serverVars().
		run()
	if err != nil {
		return nil, err
	}

	record, err := output.one()
	if err != nil {
		return nil, err
	}
	return record.toServer(t), nil
}
