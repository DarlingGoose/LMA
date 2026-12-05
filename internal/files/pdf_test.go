package files

import (
	"bytes"
	"compress/zlib"
	"strings"
	"testing"
)

func TestExtractPDFTextUncompressedAndFlateDecode(t *testing.T) {
	// 1. Uncompressed PDF content stream.
	plainPDF := []byte("%PDF-1.4\n1 0 obj\n<< /Length 40 >>\nstream\nBT /F1 12 Tf (Hello from LMA PDF) Tj ET\nendstream\nendobj\n")
	got := ExtractPDFText(plainPDF, 1024)
	if !strings.Contains(got, "Hello from LMA PDF") {
		t.Fatalf("expected uncompressed PDF text, got %q", got)
	}

	// 2. FlateDecode compressed PDF stream.
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	_, _ = zw.Write([]byte("BT (Compressed ) Tj [(PDF ) -20 (Works!)] TJ ET"))
	_ = zw.Close()

	var compPDF bytes.Buffer
	compPDF.WriteString("%PDF-1.4\n1 0 obj\n<< /Filter /FlateDecode >>\nstream\n")
	compPDF.Write(zbuf.Bytes())
	compPDF.WriteString("\nendstream\nendobj\n")

	gotComp := ExtractPDFText(compPDF.Bytes(), 1024)
	if !strings.Contains(gotComp, "Compressed PDF Works!") {
		t.Fatalf("expected compressed PDF text, got %q", gotComp)
	}
}
