package peerauth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	HeaderPodID      = "X-LMA-Peer-Pod"
	HeaderTimestamp  = "X-LMA-Peer-Timestamp"
	HeaderNonce      = "X-LMA-Peer-Nonce"
	HeaderBodySHA256 = "X-LMA-Peer-Body-SHA256"
	HeaderSignature  = "X-LMA-Peer-Signature"

	DefaultMaxSkew = 30 * time.Second
	MinSecretBytes = 32
)

var (
	ErrInvalidSecret    = errors.New("peer secret must be at least 32 bytes")
	ErrUntrustedNetwork = errors.New("peer endpoint requires a private or loopback source address")
	ErrMissingHeaders   = errors.New("missing peer authentication headers")
	ErrClockSkew        = errors.New("peer request timestamp outside allowed window")
	ErrInvalidSignature = errors.New("invalid peer request signature")
	ErrReplay           = errors.New("replayed peer request nonce")
)

// NonceStore records seen nonces until their expiry window passes so replayed
// peer requests are rejected across API pods.
type NonceStore interface {
	Claim(ctx context.Context, nonce string, expiresAt time.Time) (bool, error)
}

// MemoryNonceStore is an in-memory NonceStore suitable for single-process tests.
type MemoryNonceStore struct {
	mu    sync.Mutex
	seen  map[string]time.Time
	nowFn func() time.Time
}

func NewMemoryNonceStore() *MemoryNonceStore {
	return &MemoryNonceStore{seen: map[string]time.Time{}, nowFn: time.Now}
}

func (m *MemoryNonceStore) Claim(_ context.Context, nonce string, expiresAt time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.nowFn()
	for k, exp := range m.seen {
		if !now.Before(exp) {
			delete(m.seen, k)
		}
	}
	if _, exists := m.seen[nonce]; exists {
		return false, nil
	}
	m.seen[nonce] = expiresAt
	return true, nil
}

// MySQLNonceStore persists nonces in MySQL/MariaDB so all API pods reject replays.
type MySQLNonceStore struct {
	DB *sql.DB
}

func Migrate(ctx context.Context, db *sql.DB) error {
	_, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_peer_nonces (
		nonce VARCHAR(64) PRIMARY KEY,
		expires_at DATETIME(6) NOT NULL,
		INDEX (expires_at)
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return fmt.Errorf("migrate peer nonces: %w", err)
	}
	return nil
}

func (s MySQLNonceStore) Claim(ctx context.Context, nonce string, expiresAt time.Time) (bool, error) {
	if s.DB == nil {
		return false, errors.New("peer nonce database is not configured")
	}
	// Best-effort cleanup of expired nonces before claiming.
	_, _ = s.DB.ExecContext(ctx, `DELETE FROM lma_peer_nonces WHERE expires_at < UTC_TIMESTAMP(6) LIMIT 64`)
	res, err := s.DB.ExecContext(ctx, `INSERT IGNORE INTO lma_peer_nonces (nonce, expires_at) VALUES (?, ?)`, nonce, expiresAt.UTC())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// Signer signs outbound peer HTTP requests.
type Signer struct {
	PodID  string
	Secret []byte
	Now    func() time.Time
}

func (s Signer) Sign(req *http.Request, body []byte) error {
	if len(s.Secret) < MinSecretBytes {
		return ErrInvalidSecret
	}
	if strings.TrimSpace(s.PodID) == "" {
		return errors.New("peer pod ID is required")
	}
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	nonceBytes := make([]byte, 24)
	if _, err := rand.Read(nonceBytes); err != nil {
		return err
	}
	nonce := base64.RawURLEncoding.EncodeToString(nonceBytes)
	ts := strconv.FormatInt(now().UTC().Unix(), 10)
	bodySum := sha256.Sum256(body)
	bodyHex := hex.EncodeToString(bodySum[:])
	sig := computeSignature(s.Secret, req.Method, req.URL.RequestURI(), s.PodID, ts, nonce, bodyHex)

	req.Header.Set(HeaderPodID, s.PodID)
	req.Header.Set(HeaderTimestamp, ts)
	req.Header.Set(HeaderNonce, nonce)
	req.Header.Set(HeaderBodySHA256, bodyHex)
	req.Header.Set(HeaderSignature, sig)
	return nil
}

// Verifier validates inbound peer HTTP requests.
type Verifier struct {
	Secret         []byte
	Nonces         NonceStore
	MaxSkew        time.Duration
	Now            func() time.Time
	RequirePrivate bool
}

func (v Verifier) VerifyRequest(r *http.Request) (string, error) {
	if len(v.Secret) < MinSecretBytes {
		return "", ErrInvalidSecret
	}
	if v.RequirePrivate && !IsPrivateOrLoopback(r.RemoteAddr) {
		return "", ErrUntrustedNetwork
	}
	podID := strings.TrimSpace(r.Header.Get(HeaderPodID))
	tsStr := strings.TrimSpace(r.Header.Get(HeaderTimestamp))
	nonce := strings.TrimSpace(r.Header.Get(HeaderNonce))
	bodyHex := strings.TrimSpace(r.Header.Get(HeaderBodySHA256))
	sig := strings.TrimSpace(r.Header.Get(HeaderSignature))
	if podID == "" || tsStr == "" || nonce == "" || len(nonce) < 16 || len(nonce) > 64 || bodyHex == "" || sig == "" {
		return "", ErrMissingHeaders
	}
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return "", ErrClockSkew
	}
	nowFn := time.Now
	if v.Now != nil {
		nowFn = v.Now
	}
	maxSkew := v.MaxSkew
	if maxSkew <= 0 {
		maxSkew = DefaultMaxSkew
	}
	now := nowFn().UTC()
	delta := now.Sub(time.Unix(ts, 0).UTC())
	if delta < -maxSkew || delta > maxSkew {
		return "", ErrClockSkew
	}

	var body []byte
	if r.Body != nil {
		body, err = io.ReadAll(r.Body)
		if err != nil {
			return "", err
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	sum := sha256.Sum256(body)
	actualBodyHex := hex.EncodeToString(sum[:])
	if !hmac.Equal([]byte(actualBodyHex), []byte(bodyHex)) {
		return "", ErrInvalidSignature
	}
	expectedSig := computeSignature(v.Secret, r.Method, r.URL.RequestURI(), podID, tsStr, nonce, bodyHex)
	if !hmac.Equal([]byte(expectedSig), []byte(sig)) {
		return "", ErrInvalidSignature
	}
	if v.Nonces != nil {
		ok, err := v.Nonces.Claim(r.Context(), nonce, now.Add(2*maxSkew))
		if err != nil {
			return "", err
		}
		if !ok {
			return "", ErrReplay
		}
	}
	return podID, nil
}

// Middleware rejects unauthenticated, non-private, expired, or replayed peer requests.
func (v Verifier) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := v.VerifyRequest(r); err != nil {
			status := http.StatusUnauthorized
			if errors.Is(err, ErrUntrustedNetwork) {
				status = http.StatusForbidden
			}
			http.Error(w, "unauthorized peer request", status)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func computeSignature(secret []byte, method, requestURI, podID, timestamp, nonce, bodyHex string) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(method))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(requestURI))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(podID))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(timestamp))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(nonce))
	mac.Write([]byte{'\n'})
	mac.Write([]byte(bodyHex))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// IsPrivateOrLoopback returns true if remoteAddr is a loopback, RFC1918, ULA, or link-local IP.
func IsPrivateOrLoopback(remoteAddr string) bool {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}
