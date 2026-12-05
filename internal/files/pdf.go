package files

import (
	"bytes"
	"compress/zlib"
	"io"
	"strings"
	"unicode"
)

// ExtractPDFText performs a bounded, zero-dependency, bomb-safe plain-text
// extraction from PDF content streams (handling both uncompressed and FlateDecode
// text streams). It never executes scripts or follows external references.
func ExtractPDFText(raw []byte, maxChars int) string {
	if maxChars <= 0 {
		maxChars = 16000
	}
	if len(raw) == 0 {
		return ""
	}
	var out strings.Builder
	const maxStreamOut = 256 << 10 // 256 KiB decompression cap per stream (zip-bomb guard)

	idx := 0
	for idx < len(raw) && out.Len() < maxChars {
		sPos := bytes.Index(raw[idx:], []byte("stream"))
		if sPos < 0 {
			break
		}
		start := idx + sPos + len("stream")
		// Skip optional \r\n or \n after "stream"
		if start < len(raw) && raw[start] == '\r' {
			start++
		}
		if start < len(raw) && raw[start] == '\n' {
			start++
		}
		ePos := bytes.Index(raw[start:], []byte("endstream"))
		if ePos < 0 {
			break
		}
		streamData := bytes.TrimRight(raw[start:start+ePos], "\r\n")
		idx = start + ePos + len("endstream")

		// Attempt zlib decompression if stream looks compressed; otherwise treat as raw content stream.
		decoded := streamData
		if zr, err := zlib.NewReader(bytes.NewReader(streamData)); err == nil {
			if infl, rerr := io.ReadAll(io.LimitReader(zr, maxStreamOut)); rerr == nil && len(infl) > 0 {
				decoded = infl
			}
			_ = zr.Close()
		}

		extractTextOperators(decoded, &out, maxChars)
	}

	// Fallback: if no streams yielded text, scan the raw bytes directly for simple BT..ET blocks.
	if out.Len() == 0 {
		extractTextOperators(raw, &out, maxChars)
	}
	return strings.TrimSpace(out.String())
}

func extractTextOperators(content []byte, out *strings.Builder, maxChars int) {
	inText := false
	for i := 0; i < len(content) && out.Len() < maxChars; i++ {
		if !inText {
			if i+2 <= len(content) && content[i] == 'B' && content[i+1] == 'T' &&
				(i == 0 || isPDFDelim(content[i-1])) && (i+2 == len(content) || isPDFDelim(content[i+2])) {
				inText = true
				i++
			}
			continue
		}
		if i+2 <= len(content) && content[i] == 'E' && content[i+1] == 'T' &&
			(i == 0 || isPDFDelim(content[i-1])) && (i+2 == len(content) || isPDFDelim(content[i+2])) {
			inText = false
			if out.Len() > 0 {
				out.WriteByte('\n')
			}
			i++
			continue
		}
		if content[i] == '(' {
			depth := 1
			i++
			var token strings.Builder
			for i < len(content) && depth > 0 {
				ch := content[i]
				if ch == '\\' && i+1 < len(content) {
					i++
					next := content[i]
					switch next {
					case 'n':
						token.WriteByte('\n')
					case 'r':
						token.WriteByte('\r')
					case 't':
						token.WriteByte('\t')
					default:
						token.WriteByte(next)
					}
					i++
					continue
				}
				if ch == '(' {
					depth++
				} else if ch == ')' {
					depth--
					if depth == 0 {
						break
					}
				}
				if ch >= 0x20 && ch < 0x7f || unicode.IsSpace(rune(ch)) {
					token.WriteByte(ch)
				}
				i++
			}
			if s := token.String(); s != "" {
				if out.Len()+len(s) > maxChars {
					out.WriteString(s[:maxChars-out.Len()])
					return
				}
				out.WriteString(s)
			}
		}
	}
}

func isPDFDelim(b byte) bool {
	return b == ' ' || b == '\n' || b == '\r' || b == '\t' || b == '/' || b == '[' || b == ']' || b == '(' || b == ')'
}
