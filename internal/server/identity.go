package server

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
)

// agentIdentity validates a device credential without updating its heartbeat,
// taking a command from the queue, or exposing another device's information.
func (s *Server) agentIdentity(w http.ResponseWriter, r *http.Request) {
	header := r.Header.Get("Authorization")
	if !strings.HasPrefix(header, "Bearer ") || len(header) != 50 {
		problem(w, http.StatusUnauthorized, "设备身份无效")
		return
	}
	var identity struct {
		DeviceID   string `json:"device_id"`
		Name       string `json:"name"`
		RustDeskID string `json:"rustdesk_id"`
	}
	err := s.db.QueryRow("SELECT id,name,rustdesk_id FROM devices WHERE token_hash=? AND revoked=0", hashToken(strings.TrimPrefix(header, "Bearer "))).Scan(&identity.DeviceID, &identity.Name, &identity.RustDeskID)
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, http.StatusUnauthorized, "设备身份无效或已撤销")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	respond(w, http.StatusOK, identity)
}
