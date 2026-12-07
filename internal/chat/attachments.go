package chat

import (
	"context"
	"encoding/base64"
	"strings"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/datastore"
	"github.com/DarlingGoose/lma/internal/files"
	"github.com/DarlingGoose/lma/internal/reliability"
)

const (
	maxVisionImagesPerTurn = 4
	maxVisionImageBytes    = 4 << 20  // 4 MiB per image
	maxPDFReadBytes        = 16 << 20 // 16 MiB for PDF text extraction
	maxInlineAttachChars   = 12000
)

func attachmentTargetPath(att datastore.AttachmentRef) string {
	if p := strings.TrimSpace(att.Path); p != "" {
		return p
	}
	return strings.TrimSpace(att.Name)
}

func isImageAttachment(att datastore.AttachmentRef) bool {
	ct := strings.ToLower(strings.TrimSpace(att.ContentType))
	if ct == "image/png" || ct == "image/jpeg" || ct == "image/webp" {
		return true
	}
	lower := strings.ToLower(attachmentTargetPath(att))
	return strings.HasSuffix(lower, ".png") || strings.HasSuffix(lower, ".jpg") || strings.HasSuffix(lower, ".jpeg") || strings.HasSuffix(lower, ".webp")
}

func isPDFAttachment(att datastore.AttachmentRef) bool {
	ct := strings.ToLower(strings.TrimSpace(att.ContentType))
	if ct == "application/pdf" {
		return true
	}
	return strings.HasSuffix(strings.ToLower(attachmentTargetPath(att)), ".pdf")
}

// buildAttachmentContext formats explicit attachment metadata (and extracted text
// for non-image files) so the model knows exactly which file(s) the user attached.
func (s *Service) buildAttachmentContext(
	ctx context.Context,
	actor authz.Principal,
	convID string,
	attachments []datastore.AttachmentRef,
) string {
	if len(attachments) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n[User attached the following file(s) to this message:]\n")
	for _, att := range attachments {
		targetPath := attachmentTargetPath(att)
		label := att.Name
		if label == "" {
			label = targetPath
		}
		b.WriteString("- File: " + label)
		if targetPath != "" && targetPath != label {
			b.WriteString(" (path: " + targetPath + ")")
		}
		if att.ContentType != "" {
			b.WriteString(" [" + att.ContentType + "]")
		}
		b.WriteString("\n")

		if isImageAttachment(att) {
			b.WriteString("  (Image attached directly to this message for vision analysis.)\n")
			continue
		}
		if s.Files == nil || att.ConnectorID == "" || targetPath == "" {
			continue
		}
		readLimit := files.DefaultMaxPreview
		if isPDFAttachment(att) {
			readLimit = maxPDFReadBytes
		}
		data, entry, truncated, err := s.Files.ReadFileForTool(ctx, actor, att.ConnectorID, targetPath, convID, readLimit)
		if err != nil {
			b.WriteString("  (Could not read attached file automatically: " + err.Error() + ")\n")
			continue
		}
		content := formatFileToolContent(entry, data, truncated)
		if len(content) > maxInlineAttachChars {
			content, _ = reliability.TruncateUTF8(content, maxInlineAttachChars)
			content += "\n...(truncated)"
		}
		if strings.TrimSpace(content) != "" {
			b.WriteString("  Content:\n```\n" + content + "\n```\n")
		}
	}
	return b.String()
}

// collectVisionImagesBase64 reads permitted attached PNG/JPEG/WebP images via the
// sandboxed file service and returns base64-encoded strings for Ollama's `images` field.
func (s *Service) collectVisionImagesBase64(
	ctx context.Context,
	actor authz.Principal,
	convID string,
	attachments []datastore.AttachmentRef,
) []string {
	if s.Files == nil || len(attachments) == 0 {
		return nil
	}
	var images []string
	for _, att := range attachments {
		if len(images) >= maxVisionImagesPerTurn {
			break
		}
		if !isImageAttachment(att) {
			continue
		}
		targetPath := attachmentTargetPath(att)
		if att.ConnectorID == "" || targetPath == "" {
			continue
		}
		data, _, truncated, err := s.Files.ReadFileForTool(ctx, actor, att.ConnectorID, targetPath, convID, maxVisionImageBytes)
		if err != nil || truncated || len(data) == 0 {
			continue
		}
		images = append(images, base64.StdEncoding.EncodeToString(data))
	}
	return images
}

// formatFileToolContent extracts readable text for PDFs instead of returning raw binary bytes.
func formatFileToolContent(entry files.FileEntry, data []byte, truncated bool) string {
	ct := strings.ToLower(strings.TrimSpace(entry.ContentType))
	if ct == "application/pdf" || strings.HasSuffix(strings.ToLower(entry.Name), ".pdf") {
		extracted := files.ExtractPDFText(data, 16000)
		if extracted == "" {
			return "[PDF file contains no extractable plain text (it may be scanned/image-only).]"
		}
		return extracted
	}
	out := string(data)
	if truncated {
		out += "\n...(truncated)"
	}
	return out
}
