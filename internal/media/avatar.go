package media

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/DarlingGoose/credentials/session"
	"github.com/gorilla/mux"
)

const MaxAvatarBytes int64 = 2 << 20 // 2 MiB

var (
	ErrUnsupportedImage = errors.New("avatar must be a valid PNG, JPEG, or WebP image")
	ErrAvatarTooLarge   = errors.New("avatar exceeds 2 MiB limit")
	ErrNotFound         = errors.New("avatar not found")
)

type AvatarRecord struct {
	UserID      string
	ContentType string
	Data        []byte
	ETag        string
	UpdatedAt   time.Time
}

type Store struct {
	DB *sql.DB
}

func (s Store) EnsureSchema(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS lma_user_avatars (
		user_id VARCHAR(64) PRIMARY KEY,
		content_type VARCHAR(64) NOT NULL,
		data LONGBLOB NOT NULL,
		etag VARCHAR(64) NOT NULL,
		updated_at DATETIME(6) NOT NULL
	) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`)
	if err != nil {
		return fmt.Errorf("ensure avatar schema: %w", err)
	}
	return nil
}

// ValidateAvatarBytes verifies magic bytes strictly (PNG, JPEG, WebP only; rejects SVG/HTML/scripts).
func ValidateAvatarBytes(data []byte) (string, error) {
	if int64(len(data)) == 0 {
		return "", ErrUnsupportedImage
	}
	if int64(len(data)) > MaxAvatarBytes {
		return "", ErrAvatarTooLarge
	}
	probeLen := len(data)
	if probeLen > 512 {
		probeLen = 512
	}
	detected := strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(data[:probeLen]), ";")[0]))
	switch detected {
	case "image/png", "image/jpeg", "image/webp":
		return detected, nil
	default:
		return "", ErrUnsupportedImage
	}
}

func (s Store) PutAvatar(ctx context.Context, userID string, data []byte) (AvatarRecord, error) {
	ct, err := ValidateAvatarBytes(data)
	if err != nil {
		return AvatarRecord{}, err
	}
	sum := sha256.Sum256(data)
	etag := hex.EncodeToString(sum[:16])
	now := time.Now().UTC()
	_, err = s.DB.ExecContext(ctx,
		`INSERT INTO lma_user_avatars (user_id, content_type, data, etag, updated_at)
		 VALUES (?,?,?,?,?)
		 ON DUPLICATE KEY UPDATE content_type=VALUES(content_type), data=VALUES(data), etag=VALUES(etag), updated_at=VALUES(updated_at)`,
		userID, ct, data, etag, now,
	)
	if err != nil {
		return AvatarRecord{}, err
	}
	return AvatarRecord{
		UserID:      userID,
		ContentType: ct,
		Data:        data,
		ETag:        etag,
		UpdatedAt:   now,
	}, nil
}

func (s Store) GetAvatar(ctx context.Context, userID string) (AvatarRecord, error) {
	var rec AvatarRecord
	err := s.DB.QueryRowContext(ctx,
		`SELECT user_id, content_type, data, etag, updated_at FROM lma_user_avatars WHERE user_id=?`, userID,
	).Scan(&rec.UserID, &rec.ContentType, &rec.Data, &rec.ETag, &rec.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return AvatarRecord{}, ErrNotFound
	}
	return rec, err
}

func (s Store) GetAvatarETag(ctx context.Context, userID string) string {
	var etag string
	if err := s.DB.QueryRowContext(ctx, `SELECT etag FROM lma_user_avatars WHERE user_id=?`, userID).Scan(&etag); err != nil {
		return ""
	}
	return etag
}

func (s Store) DeleteAvatar(ctx context.Context, userID string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM lma_user_avatars WHERE user_id=?`, userID)
	return err
}

type Service struct {
	Store       Store
	SessionUser func(r *http.Request) (*session.UserSessionData, error)
}

func (s Service) requireBrowserUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	if strings.TrimSpace(r.Header.Get("Authorization")) != "" {
		http.Error(w, "browser session required", http.StatusUnauthorized)
		return "", false
	}
	u, err := s.SessionUser(r)
	if err != nil || u == nil || !u.SignedIn || u.UserID == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return "", false
	}
	return u.UserID, true
}

// HandleUploadAvatar serves PUT /v1/user/avatar (accepts raw image body or multipart form field "file").
func (s Service) HandleUploadAvatar(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	var data []byte
	var err error
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(MaxAvatarBytes + 64<<10); err != nil {
			http.Error(w, "invalid multipart upload", http.StatusBadRequest)
			return
		}
		f, _, ferr := r.FormFile("file")
		if ferr != nil {
			http.Error(w, "file field is required", http.StatusBadRequest)
			return
		}
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(f, MaxAvatarBytes+1))
	} else {
		data, err = io.ReadAll(io.LimitReader(r.Body, MaxAvatarBytes+1))
	}
	if err != nil {
		http.Error(w, "failed to read upload", http.StatusBadRequest)
		return
	}
	rec, err := s.Store.PutAvatar(r.Context(), userID, data)
	if errors.Is(err, ErrAvatarTooLarge) {
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	if errors.Is(err, ErrUnsupportedImage) {
		http.Error(w, err.Error(), http.StatusUnsupportedMediaType)
		return
	}
	if err != nil {
		http.Error(w, "failed to save avatar", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"avatar_url":   fmt.Sprintf("/v1/users/%s/avatar?v=%s", userID, rec.ETag),
		"content_type": rec.ContentType,
		"etag":         rec.ETag,
	})
}

// HandleDeleteAvatar serves DELETE /v1/user/avatar.
func (s Service) HandleDeleteAvatar(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireBrowserUser(w, r)
	if !ok {
		return
	}
	if err := s.Store.DeleteAvatar(r.Context(), userID); err != nil {
		http.Error(w, "failed to delete avatar", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// HandleGetUserAvatar serves GET /v1/users/{userId}/avatar.
func (s Service) HandleGetUserAvatar(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireBrowserUser(w, r); !ok {
		return
	}
	targetID := mux.Vars(r)["userId"]
	rec, err := s.Store.GetAvatar(r.Context(), targetID)
	if errors.Is(err, ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "failed to load avatar", http.StatusInternalServerError)
		return
	}
	quotedETag := `"` + rec.ETag + `"`
	if r.Header.Get("If-None-Match") == quotedETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", rec.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("ETag", quotedETag)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(rec.Data)
}
