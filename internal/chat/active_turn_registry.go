package chat

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

const chatPeerForwardHeader = "X-LMA-Chat-Forwarded"

// The live stream stays in its API pod's memory. This short-lived row lets a
// different API pod forward browser reconnects and decisions to that owner.
func (s *Service) registerActiveTurnOwner(convID, turnID, userID string) {
	if s.FollowUps.DB == nil || s.PeerURL == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = s.FollowUps.DB.ExecContext(ctx, `INSERT INTO lma_chat_active_turns
		(conversation_id,turn_id,owner_user_id,owner_peer_url,expires_at)
		VALUES (?,?,?,?,?) ON DUPLICATE KEY UPDATE
		turn_id=VALUES(turn_id),owner_user_id=VALUES(owner_user_id),
		owner_peer_url=VALUES(owner_peer_url),approval_call_id='',expires_at=VALUES(expires_at)`,
		convID, turnID, userID, s.PeerURL, time.Now().UTC().Add(16*time.Minute))
}

func (s *Service) unregisterActiveTurnOwner(convID, turnID string) {
	if s.FollowUps.DB == nil || s.PeerURL == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = s.FollowUps.DB.ExecContext(ctx,
		`DELETE FROM lma_chat_active_turns WHERE conversation_id=? AND turn_id=? AND owner_peer_url=?`,
		convID, turnID, s.PeerURL)
}

func (s *Service) setActiveApproval(convID, turnID, callID string) {
	if s.FollowUps.DB == nil || s.PeerURL == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = s.FollowUps.DB.ExecContext(ctx,
		`UPDATE lma_chat_active_turns SET approval_call_id=? WHERE conversation_id=? AND turn_id=? AND owner_peer_url=?`,
		callID, convID, turnID, s.PeerURL)
}

func (s *Service) lookupActiveTurnPeer(ctx context.Context, field, id string) string {
	if s.FollowUps.DB == nil || s.PeerURL == "" || id == "" {
		return ""
	}
	var query string
	switch field {
	case "conversation_id":
		query = `SELECT owner_peer_url FROM lma_chat_active_turns WHERE conversation_id=? AND expires_at>UTC_TIMESTAMP(6)`
	case "turn_id":
		query = `SELECT owner_peer_url FROM lma_chat_active_turns WHERE turn_id=? AND expires_at>UTC_TIMESTAMP(6)`
	case "approval_call_id":
		query = `SELECT owner_peer_url FROM lma_chat_active_turns WHERE approval_call_id=? AND expires_at>UTC_TIMESTAMP(6)`
	default:
		return ""
	}
	var peer string
	if err := s.FollowUps.DB.QueryRowContext(ctx, query, id).Scan(&peer); err != nil && err != sql.ErrNoRows {
		return ""
	}
	if strings.TrimRight(peer, "/") == strings.TrimRight(s.PeerURL, "/") {
		return ""
	}
	return peer
}

func (s *Service) forwardActiveTurnRequest(w http.ResponseWriter, r *http.Request, peer string) bool {
	if peer == "" || r.Header.Get(chatPeerForwardHeader) != "" {
		return false
	}
	target, err := url.Parse(peer)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" {
		return false
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	proxy.FlushInterval = -1
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		originalDirector(req)
		req.Header.Set(chatPeerForwardHeader, "1")
	}
	proxy.ServeHTTP(w, r)
	return true
}
