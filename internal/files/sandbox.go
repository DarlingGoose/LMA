package files

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrPathEscape       = errors.New("path escapes sandbox root")
	ErrDisallowedType   = errors.New("file type is not allowed by policy")
	ErrQuotaExceeded    = errors.New("file quota exceeded")
	ErrPermissionDenied = errors.New("operation not permitted by file connector policy")
	ErrAuditFailed      = errors.New("local audit write failed; operation aborted")
	ErrHardLinkRejected = errors.New("hard-linked or special files are rejected")
)

type ActorContext struct {
	UserID         string `json:"user_id"`
	ConnectorID    string `json:"connector_id,omitempty"`
	ConversationID string `json:"conversation_id,omitempty"`
	ToolName       string `json:"tool_name,omitempty"`
}

type FileEntry struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Path        string    `json:"path"` // strictly relative, POSIX-style (e.g. "docs/notes.md")
	IsDir       bool      `json:"is_dir"`
	SizeBytes   int64     `json:"size_bytes"`
	ContentType string    `json:"content_type,omitempty"`
	ModifiedAt  time.Time `json:"modified_at"`
}

type QuotaStatus struct {
	FriendlyRootName string `json:"friendly_root_name"`
	UsedBytes        int64  `json:"used_bytes"`
	MaxTotalBytes    int64  `json:"max_total_bytes"`
	RemainingBytes   int64  `json:"remaining_bytes"`
	FileCount        int    `json:"file_count"`
	MaxFileCount     int    `json:"max_file_count"`
	MaxFileBytes     int64  `json:"max_file_bytes"`
}

type ListOptions struct {
	Dir    string
	Search string
	SortBy string // name | size | modified
	Offset int
	Limit  int
}

type sandboxMount struct {
	label     string
	canonRoot string
	root      *os.Root
}

// Sandbox enforces canonical-root confinement, MIME/extension checks, atomic
// uploads, concurrent quota reservations, and fail-closed local auditing.
type Sandbox struct {
	cfg          Config
	canonRoot    string
	root         *os.Root
	mounts       []sandboxMount
	mountByLabel map[string]*sandboxMount
	multiMount   bool
	audit        *AuditLogger

	quotaMu       sync.Mutex
	reservedBytes int64
	reservedCount int
}

func NewSandbox(cfg Config, audit *AuditLogger) (*Sandbox, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if audit == nil {
		var err error
		audit, err = NewAuditLogger(cfg.AuditLogPath)
		if err != nil {
			return nil, err
		}
	}
	dirMounts := cfg.EffectiveDirs()
	mounts := make([]sandboxMount, 0, len(dirMounts))
	closeOpened := func() {
		for _, m := range mounts {
			if m.root != nil {
				_ = m.root.Close()
			}
		}
	}
	for _, dm := range dirMounts {
		canonRoot, err := filepath.EvalSymlinks(dm.Path)
		if err != nil {
			closeOpened()
			return nil, err
		}
		root, err := os.OpenRoot(canonRoot)
		if err != nil {
			closeOpened()
			return nil, fmt.Errorf("open sandbox root %q: %w", dm.Label, err)
		}
		mounts = append(mounts, sandboxMount{
			label:     dm.Label,
			canonRoot: canonRoot,
			root:      root,
		})
	}
	s := &Sandbox{
		cfg:          cfg,
		canonRoot:    mounts[0].canonRoot,
		root:         mounts[0].root,
		mounts:       mounts,
		mountByLabel: make(map[string]*sandboxMount, len(mounts)),
		multiMount:   len(mounts) > 1,
		audit:        audit,
	}
	for i := range s.mounts {
		s.mountByLabel[strings.ToLower(s.mounts[i].label)] = &s.mounts[i]
	}
	return s, nil
}

func (s *Sandbox) Close() error {
	var firstErr error
	for _, m := range s.mounts {
		if m.root != nil {
			if err := m.root.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func (s *Sandbox) Config() Config {
	return s.cfg
}

func (s *Sandbox) Audit() *AuditLogger {
	return s.audit
}

func (s *Sandbox) FriendlyName() string {
	if len(s.mounts) > 1 {
		labels := make([]string, 0, len(s.mounts))
		for _, m := range s.mounts {
			labels = append(labels, m.label)
		}
		return strings.Join(labels, ", ")
	}
	if s.cfg.Label != "" {
		return s.cfg.Label
	}
	if len(s.mounts) == 1 && s.mounts[0].label != "" {
		return s.mounts[0].label
	}
	return filepath.Base(s.canonRoot)
}

func (s *Sandbox) resolveMountPath(rel string) (*sandboxMount, string, error) {
	if !s.multiMount {
		return &s.mounts[0], rel, nil
	}
	if rel == "." || rel == "" {
		return nil, ".", nil
	}
	label := rel
	subRel := "."
	if idx := strings.IndexByte(rel, '/'); idx >= 0 {
		label = rel[:idx]
		subRel = rel[idx+1:]
		if subRel == "" {
			subRel = "."
		}
	}
	m, ok := s.mountByLabel[strings.ToLower(label)]
	if !ok {
		return nil, "", fmt.Errorf("%w: unknown directory label %q", os.ErrNotExist, label)
	}
	return m, subRel, nil
}

func (s *Sandbox) externalPath(m *sandboxMount, innerRel string) string {
	if !s.multiMount {
		return innerRel
	}
	if innerRel == "." || innerRel == "" {
		return m.label
	}
	return path.Join(m.label, innerRel)
}

func fileIDForRel(rel string) string {
	sum := sha256.Sum256([]byte(rel))
	return hex.EncodeToString(sum[:12])
}

// SanitizeRelPath validates a caller-supplied relative path and rejects absolute paths,
// "..", NUL/control characters, backslashes, and Windows drive letters.
func SanitizeRelPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" || p == "/" || p == "." {
		return ".", nil
	}
	if strings.ContainsRune(p, 0) || strings.Contains(p, "\\") {
		return "", ErrPathEscape
	}
	if strings.HasPrefix(p, "/") || (len(p) >= 2 && p[1] == ':') {
		return "", ErrPathEscape
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return "", ErrPathEscape
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", ErrPathEscape
		}
	}
	cleaned := path.Clean(p)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", ErrPathEscape
	}
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == ".." {
			return "", ErrPathEscape
		}
	}
	return cleaned, nil
}

func (s *Sandbox) checkRegularNoHardLink(info fs.FileInfo) error {
	if !info.Mode().IsRegular() {
		return ErrHardLinkRejected
	}
	return checkPlatformHardLink(info)
}

func (s *Sandbox) isAllowedMIME(filename, detected string) (string, bool) {
	baseDetected := strings.ToLower(strings.TrimSpace(strings.Split(detected, ";")[0]))
	ext := strings.ToLower(filepath.Ext(filename))
	extMIME := ""
	switch ext {
	case ".md", ".markdown":
		extMIME = "text/markdown"
	case ".html", ".htm":
		extMIME = "text/html"
	case ".txt", ".log", ".yaml", ".yml", ".go", ".ts", ".js", ".css", ".py", ".sh":
		extMIME = "text/plain"
	case ".csv":
		extMIME = "text/csv"
	case ".json":
		extMIME = "application/json"
	case ".png":
		extMIME = "image/png"
	case ".jpg", ".jpeg":
		extMIME = "image/jpeg"
	case ".webp":
		extMIME = "image/webp"
	case ".svg":
		extMIME = "image/svg+xml"
	case ".pdf":
		extMIME = "application/pdf"
	case ".wav":
		extMIME = "audio/wav"
	case ".mp3":
		extMIME = "audio/mpeg"
	case ".webm":
		extMIME = "audio/webm"
	case ".ogg":
		extMIME = "audio/ogg"
	default:
		if m := mime.TypeByExtension(ext); m != "" {
			extMIME = strings.ToLower(strings.TrimSpace(strings.Split(m, ";")[0]))
		}
	}

	// Defeat MIME spoofing: binary/executable content pretending to be text/image is rejected.
	if extMIME == "" {
		return baseDetected, false
	}
	switch {
	case strings.HasPrefix(extMIME, "text/") || extMIME == "application/json":
		if !strings.HasPrefix(baseDetected, "text/") && baseDetected != "application/json" && baseDetected != "application/octet-stream" {
			return baseDetected, false
		}
		// Reject raw binary bytes masquerading as text.
		if baseDetected == "application/octet-stream" {
			return baseDetected, false
		}
	case extMIME == "image/svg+xml":
		// Go's http.DetectContentType detects SVG as text/xml or text/plain.
		if !strings.HasPrefix(baseDetected, "text/") && baseDetected != "image/svg+xml" && baseDetected != "application/xml" {
			return baseDetected, false
		}
	case strings.HasPrefix(extMIME, "image/"):
		if baseDetected != extMIME {
			return baseDetected, false
		}
	case extMIME == "application/pdf":
		if baseDetected != "application/pdf" {
			return baseDetected, false
		}
	case strings.HasPrefix(extMIME, "audio/"):
		// Go's http.DetectContentType detects WAV as audio/wave, MP3 as audio/mpeg or application/octet-stream (ID3), OGG as application/ogg, WebM as video/webm.
		validAudio := baseDetected == extMIME ||
			(extMIME == "audio/wav" && baseDetected == "audio/wave") ||
			(extMIME == "audio/ogg" && baseDetected == "application/ogg") ||
			(extMIME == "audio/webm" && baseDetected == "video/webm")
		if !validAudio {
			return baseDetected, false
		}
	default:
		if baseDetected != extMIME {
			return baseDetected, false
		}
	}

	for _, allowed := range s.cfg.AllowedTypes {
		if strings.EqualFold(strings.TrimSpace(allowed), extMIME) {
			return extMIME, true
		}
	}
	return extMIME, false
}

func (s *Sandbox) detectFileMIMEInRoot(root *os.Root, rel string) (string, bool, error) {
	f, err := root.Open(rel)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	if err := s.checkRegularNoHardLink(info); err != nil {
		return "", false, err
	}
	buf := make([]byte, 512)
	n, rerr := f.Read(buf)
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return "", false, rerr
	}
	detected := "text/plain"
	if n > 0 {
		detected = http.DetectContentType(buf[:n])
	}
	mimeType, ok := s.isAllowedMIME(rel, detected)
	return mimeType, ok, nil
}

func (s *Sandbox) scanUsageLocked() (usedBytes int64, fileCount int, err error) {
	for _, m := range s.mounts {
		werr := fs.WalkDir(m.root.FS(), ".", func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || p == "." {
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if d.IsDir() {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil || !info.Mode().IsRegular() {
				return nil
			}
			usedBytes += info.Size()
			fileCount++
			return nil
		})
		if werr != nil && err == nil {
			err = werr
		}
	}
	return usedBytes, fileCount, err
}

func (s *Sandbox) QuotaStatus() (QuotaStatus, error) {
	s.quotaMu.Lock()
	defer s.quotaMu.Unlock()
	used, count, err := s.scanUsageLocked()
	if err != nil {
		return QuotaStatus{}, err
	}
	totalUsed := used + s.reservedBytes
	rem := s.cfg.MaxTotalBytes - totalUsed
	if rem < 0 {
		rem = 0
	}
	return QuotaStatus{
		FriendlyRootName: s.FriendlyName(),
		UsedBytes:        totalUsed,
		MaxTotalBytes:    s.cfg.MaxTotalBytes,
		RemainingBytes:   rem,
		FileCount:        count + s.reservedCount,
		MaxFileCount:     s.cfg.MaxFileCount,
		MaxFileBytes:     s.cfg.MaxFileBytes,
	}, nil
}

func (s *Sandbox) List(actor ActorContext, opts ListOptions) ([]FileEntry, int, error) {
	if !s.cfg.AllowRead {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "list", RelativePath: opts.Dir, Outcome: "deny", Error: ErrPermissionDenied.Error()})
		return nil, 0, ErrPermissionDenied
	}
	relDir, err := SanitizeRelPath(opts.Dir)
	if err != nil {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "list", RelativePath: opts.Dir, Outcome: "deny", Error: err.Error()})
		return nil, 0, err
	}

	needle := strings.ToLower(strings.TrimSpace(opts.Search))
	var entries []FileEntry

	walkMountSearch := func(m *sandboxMount, startRel string) {
		_ = fs.WalkDir(m.root.FS(), startRel, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil || p == startRel {
				return nil
			}
			if d.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			if !strings.Contains(strings.ToLower(d.Name()), needle) {
				return nil
			}
			info, ierr := d.Info()
			if ierr != nil {
				return nil
			}
			extPath := s.externalPath(m, p)
			if d.IsDir() {
				entries = append(entries, FileEntry{
					ID:         fileIDForRel(extPath),
					Name:       d.Name(),
					Path:       extPath,
					IsDir:      true,
					ModifiedAt: info.ModTime().UTC(),
				})
				return nil
			}
			ct, ok, derr := s.detectFileMIMEInRoot(m.root, p)
			if derr != nil || !ok {
				return nil
			}
			entries = append(entries, FileEntry{
				ID:          fileIDForRel(extPath),
				Name:        d.Name(),
				Path:        extPath,
				IsDir:       false,
				SizeBytes:   info.Size(),
				ContentType: ct,
				ModifiedAt:  info.ModTime().UTC(),
			})
			return nil
		})
	}

	if s.multiMount && relDir == "." {
		if needle != "" {
			for i := range s.mounts {
				walkMountSearch(&s.mounts[i], ".")
			}
		} else {
			for i := range s.mounts {
				m := &s.mounts[i]
				mod := time.Now().UTC()
				if st, serr := os.Stat(m.canonRoot); serr == nil {
					mod = st.ModTime().UTC()
				}
				entries = append(entries, FileEntry{
					ID:         fileIDForRel(m.label),
					Name:       m.label,
					Path:       m.label,
					IsDir:      true,
					ModifiedAt: mod,
				})
			}
		}
	} else {
		m, innerDir, rerr := s.resolveMountPath(relDir)
		if rerr != nil {
			return nil, 0, rerr
		}
		if needle != "" {
			walkMountSearch(m, innerDir)
		} else {
			dirF, err := m.root.Open(innerDir)
			if err != nil {
				return nil, 0, err
			}
			dirEntries, rerr := dirF.ReadDir(-1)
			_ = dirF.Close()
			if rerr != nil {
				return nil, 0, rerr
			}
			for _, d := range dirEntries {
				if d.Type()&fs.ModeSymlink != 0 || strings.HasPrefix(d.Name(), ".lma-upload-") {
					continue
				}
				childRel := d.Name()
				if innerDir != "." {
					childRel = path.Join(innerDir, d.Name())
				}
				extPath := s.externalPath(m, childRel)
				info, ierr := d.Info()
				if ierr != nil {
					continue
				}
				if d.IsDir() {
					entries = append(entries, FileEntry{
						ID:         fileIDForRel(extPath),
						Name:       d.Name(),
						Path:       extPath,
						IsDir:      true,
						ModifiedAt: info.ModTime().UTC(),
					})
					continue
				}
				ct, ok, derr := s.detectFileMIMEInRoot(m.root, childRel)
				if derr != nil || !ok {
					continue
				}
				entries = append(entries, FileEntry{
					ID:          fileIDForRel(extPath),
					Name:        d.Name(),
					Path:        extPath,
					IsDir:       false,
					SizeBytes:   info.Size(),
					ContentType: ct,
					ModifiedAt:  info.ModTime().UTC(),
				})
			}
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		switch opts.SortBy {
		case "size":
			return entries[i].SizeBytes > entries[j].SizeBytes
		case "modified":
			return entries[i].ModifiedAt.After(entries[j].ModifiedAt)
		default:
			return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
		}
	})

	total := len(entries)
	offset := opts.Offset
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	limit := opts.Limit
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	end := offset + limit
	if end > total {
		end = total
	}

	_ = s.audit.Record(AuditEntry{
		ActorUserID:    actor.UserID,
		ConnectorID:    actor.ConnectorID,
		ConversationID: actor.ConversationID,
		ToolName:       actor.ToolName,
		Operation:      "list",
		RelativePath:   relDir,
		Outcome:        "allow",
	})
	return entries[offset:end], total, nil
}

// ReadBounded reads up to maxBytes of an allowed regular file inside the sandbox.
func (s *Sandbox) ReadBounded(actor ActorContext, rawRel string, maxBytes int64) ([]byte, FileEntry, bool, error) {
	if !s.cfg.AllowRead {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "read", RelativePath: rawRel, Outcome: "deny", Error: ErrPermissionDenied.Error()})
		return nil, FileEntry{}, false, ErrPermissionDenied
	}
	rel, err := SanitizeRelPath(rawRel)
	if err != nil || rel == "." {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "read", RelativePath: rawRel, Outcome: "deny", Error: ErrPathEscape.Error()})
		return nil, FileEntry{}, false, ErrPathEscape
	}
	m, innerRel, rerr := s.resolveMountPath(rel)
	if rerr != nil || m == nil || innerRel == "." {
		errOut := rerr
		if errOut == nil {
			errOut = ErrPathEscape
		}
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "read", RelativePath: rel, Outcome: "deny", Error: errOut.Error()})
		return nil, FileEntry{}, false, errOut
	}
	if maxBytes <= 0 || maxBytes > s.cfg.MaxFileBytes {
		maxBytes = s.cfg.MaxFileBytes
	}

	f, err := m.root.Open(innerRel)
	if err != nil {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "read", RelativePath: rel, Outcome: "deny", Error: err.Error()})
		return nil, FileEntry{}, false, err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, FileEntry{}, false, err
	}
	if err := s.checkRegularNoHardLink(info); err != nil {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "read", RelativePath: rel, Outcome: "deny", Error: err.Error()})
		return nil, FileEntry{}, false, err
	}

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, FileEntry{}, false, err
	}
	truncated := int64(len(data)) > maxBytes
	if truncated {
		data = data[:maxBytes]
	}

	detected := "text/plain"
	if len(data) > 0 {
		probeLen := len(data)
		if probeLen > 512 {
			probeLen = 512
		}
		detected = http.DetectContentType(data[:probeLen])
	}
	ct, allowed := s.isAllowedMIME(rel, detected)
	if !allowed {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "read", RelativePath: rel, Outcome: "deny", Error: ErrDisallowedType.Error()})
		return nil, FileEntry{}, false, ErrDisallowedType
	}

	entry := FileEntry{
		ID:          fileIDForRel(rel),
		Name:        path.Base(rel),
		Path:        rel,
		IsDir:       false,
		SizeBytes:   info.Size(),
		ContentType: ct,
		ModifiedAt:  info.ModTime().UTC(),
	}
	_ = s.audit.Record(AuditEntry{
		ActorUserID:    actor.UserID,
		ConnectorID:    actor.ConnectorID,
		ConversationID: actor.ConversationID,
		ToolName:       actor.ToolName,
		Operation:      "read",
		RelativePath:   rel,
		FileID:         entry.ID,
		Bytes:          int64(len(data)),
		Outcome:        "allow",
	})
	return data, entry, truncated, nil
}

// Upload streams content into a temporary file with concurrent quota reservation,
// MIME verification, fail-closed audit logging, and atomic rename.
func (s *Sandbox) Upload(actor ActorContext, rawRel string, declaredSize int64, r io.Reader) (FileEntry, error) {
	if !s.cfg.AllowWrite {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "upload", RelativePath: rawRel, Outcome: "deny", Error: ErrPermissionDenied.Error()})
		return FileEntry{}, ErrPermissionDenied
	}
	rel, err := SanitizeRelPath(rawRel)
	if err != nil || rel == "." {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "upload", RelativePath: rawRel, Outcome: "deny", Error: ErrPathEscape.Error()})
		return FileEntry{}, ErrPathEscape
	}
	m, innerRel, rerr := s.resolveMountPath(rel)
	if rerr != nil || m == nil || innerRel == "." {
		errOut := rerr
		if errOut == nil {
			errOut = errors.New("select a labeled directory before uploading (e.g. '<label>/filename.txt')")
		}
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "upload", RelativePath: rel, Outcome: "deny", Error: errOut.Error()})
		return FileEntry{}, errOut
	}
	if declaredSize > s.cfg.MaxFileBytes {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "upload", RelativePath: rel, Outcome: "deny", Error: ErrQuotaExceeded.Error()})
		return FileEntry{}, ErrQuotaExceeded
	}

	// Reserve worst-case quota atomically so concurrent uploads cannot exceed limits.
	reserveBytes := declaredSize
	if reserveBytes <= 0 {
		reserveBytes = s.cfg.MaxFileBytes
	}
	s.quotaMu.Lock()
	used, count, scanErr := s.scanUsageLocked()
	if scanErr != nil {
		s.quotaMu.Unlock()
		return FileEntry{}, scanErr
	}
	if count+s.reservedCount+1 > s.cfg.MaxFileCount || used+s.reservedBytes+reserveBytes > s.cfg.MaxTotalBytes {
		s.quotaMu.Unlock()
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "upload", RelativePath: rel, Outcome: "deny", Error: ErrQuotaExceeded.Error()})
		return FileEntry{}, ErrQuotaExceeded
	}
	s.reservedBytes += reserveBytes
	s.reservedCount++
	s.quotaMu.Unlock()

	defer func() {
		s.quotaMu.Lock()
		s.reservedBytes -= reserveBytes
		s.reservedCount--
		s.quotaMu.Unlock()
	}()

	// Ensure parent directory exists inside root.
	parentRel := path.Dir(innerRel)
	if parentRel != "." && parentRel != "" {
		if err := m.root.MkdirAll(parentRel, 0o750); err != nil {
			return FileEntry{}, err
		}
	}

	tmpRel := fmt.Sprintf(".lma-upload-%d-%s.tmp", time.Now().UnixNano(), fileIDForRel(rel))
	if parentRel != "." && parentRel != "" {
		tmpRel = path.Join(parentRel, tmpRel)
	}
	tmpF, err := m.root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o640)
	if err != nil {
		return FileEntry{}, err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = m.root.Remove(tmpRel)
		}
	}()

	var headerBuf [512]byte
	var headerLen int
	var written int64
	buf := make([]byte, 32<<10)
	for {
		n, rerr := r.Read(buf)
		if n > 0 {
			if written+int64(n) > s.cfg.MaxFileBytes {
				_ = tmpF.Close()
				_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "upload", RelativePath: rel, Bytes: written, Outcome: "deny", Error: ErrQuotaExceeded.Error()})
				return FileEntry{}, ErrQuotaExceeded
			}
			if headerLen < len(headerBuf) {
				cp := copy(headerBuf[headerLen:], buf[:n])
				headerLen += cp
			}
			if _, werr := tmpF.Write(buf[:n]); werr != nil {
				_ = tmpF.Close()
				return FileEntry{}, werr
			}
			written += int64(n)
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			_ = tmpF.Close()
			_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "upload", RelativePath: rel, Bytes: written, Outcome: "error", Error: rerr.Error()})
			return FileEntry{}, rerr
		}
	}
	if err := tmpF.Sync(); err != nil {
		_ = tmpF.Close()
		return FileEntry{}, err
	}
	if err := tmpF.Close(); err != nil {
		return FileEntry{}, err
	}

	detected := "text/plain"
	if headerLen > 0 {
		detected = http.DetectContentType(headerBuf[:headerLen])
	}
	ct, allowed := s.isAllowedMIME(rel, detected)
	if !allowed {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "upload", RelativePath: rel, Bytes: written, Outcome: "deny", Error: ErrDisallowedType.Error()})
		return FileEntry{}, ErrDisallowedType
	}

	// Fail-closed audit write BEFORE committing the atomic rename!
	entry := FileEntry{
		ID:          fileIDForRel(rel),
		Name:        path.Base(rel),
		Path:        rel,
		IsDir:       false,
		SizeBytes:   written,
		ContentType: ct,
		ModifiedAt:  time.Now().UTC(),
	}
	if err := s.audit.Record(AuditEntry{
		ActorUserID:    actor.UserID,
		ConnectorID:    actor.ConnectorID,
		ConversationID: actor.ConversationID,
		Operation:      "upload",
		RelativePath:   rel,
		FileID:         entry.ID,
		Bytes:          written,
		Outcome:        "allow",
	}); err != nil {
		return FileEntry{}, fmt.Errorf("%w: %v", ErrAuditFailed, err)
	}

	if err := m.root.Rename(tmpRel, innerRel); err != nil {
		return FileEntry{}, err
	}
	cleanupTmp = false
	return entry, nil
}

func (s *Sandbox) Rename(actor ActorContext, oldRaw, newRaw string) (FileEntry, error) {
	if !s.cfg.AllowRename || !s.cfg.AllowWrite {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "rename", RelativePath: oldRaw, Outcome: "deny", Error: ErrPermissionDenied.Error()})
		return FileEntry{}, ErrPermissionDenied
	}
	oldRel, err := SanitizeRelPath(oldRaw)
	if err != nil || oldRel == "." {
		return FileEntry{}, ErrPathEscape
	}
	newRel, err := SanitizeRelPath(newRaw)
	if err != nil || newRel == "." {
		return FileEntry{}, ErrPathEscape
	}
	oldMount, oldInner, rerr := s.resolveMountPath(oldRel)
	if rerr != nil || oldMount == nil || oldInner == "." {
		return FileEntry{}, ErrPathEscape
	}
	newMount, newInner, rerr := s.resolveMountPath(newRel)
	if rerr != nil || newMount == nil || newInner == "." {
		return FileEntry{}, ErrPathEscape
	}
	if oldMount != newMount {
		return FileEntry{}, errors.New("cannot rename across different file directories")
	}
	ct, ok, err := s.detectFileMIMEInRoot(oldMount.root, oldInner)
	if err != nil {
		return FileEntry{}, err
	}
	if !ok {
		return FileEntry{}, ErrDisallowedType
	}
	// Ensure destination extension is also compatible with content type.
	if _, dstOk := s.isAllowedMIME(newInner, ct); !dstOk {
		return FileEntry{}, ErrDisallowedType
	}

	if err := s.audit.Record(AuditEntry{
		ActorUserID:  actor.UserID,
		ConnectorID:  actor.ConnectorID,
		Operation:    "rename",
		RelativePath: oldRel + " -> " + newRel,
		FileID:       fileIDForRel(newRel),
		Outcome:      "allow",
	}); err != nil {
		return FileEntry{}, fmt.Errorf("%w: %v", ErrAuditFailed, err)
	}

	if err := oldMount.root.Rename(oldInner, newInner); err != nil {
		return FileEntry{}, err
	}
	info, _ := oldMount.root.Stat(newInner)
	var sz int64
	mod := time.Now().UTC()
	if info != nil {
		sz = info.Size()
		mod = info.ModTime().UTC()
	}
	return FileEntry{
		ID:          fileIDForRel(newRel),
		Name:        path.Base(newRel),
		Path:        newRel,
		SizeBytes:   sz,
		ContentType: ct,
		ModifiedAt:  mod,
	}, nil
}

func (s *Sandbox) Delete(actor ActorContext, rawRel string) error {
	if !s.cfg.AllowDelete {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "delete", RelativePath: rawRel, Outcome: "deny", Error: ErrPermissionDenied.Error()})
		return ErrPermissionDenied
	}
	rel, err := SanitizeRelPath(rawRel)
	if err != nil || rel == "." {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "delete", RelativePath: rawRel, Outcome: "deny", Error: ErrPathEscape.Error()})
		return ErrPathEscape
	}
	m, innerRel, rerr := s.resolveMountPath(rel)
	if rerr != nil || m == nil || innerRel == "." {
		_ = s.audit.Record(AuditEntry{ActorUserID: actor.UserID, ConnectorID: actor.ConnectorID, Operation: "delete", RelativePath: rel, Outcome: "deny", Error: ErrPathEscape.Error()})
		return ErrPathEscape
	}
	if err := s.audit.Record(AuditEntry{
		ActorUserID:  actor.UserID,
		ConnectorID:  actor.ConnectorID,
		Operation:    "delete",
		RelativePath: rel,
		FileID:       fileIDForRel(rel),
		Outcome:      "allow",
	}); err != nil {
		return fmt.Errorf("%w: %v", ErrAuditFailed, err)
	}
	return m.root.Remove(innerRel)
}
