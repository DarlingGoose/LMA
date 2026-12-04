package tunnel

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

func TestWireEncodingBigEndianAndLimits(t *testing.T) {
	var buf bytes.Buffer
	env := StreamEnvelope{
		RequestID:           "req-1",
		ConnectorGeneration: 3,
		Service:             "ollama",
		TargetID:            "/api/chat",
		Method:              "POST",
		ContentType:         "application/json",
	}
	if err := WriteStreamHeader(&buf, StreamModel, env); err != nil {
		t.Fatalf("WriteStreamHeader: %v", err)
	}
	raw := buf.Bytes()
	if raw[0] != StreamModel {
		t.Fatalf("stream type = 0x%02x, want 0x%02x", raw[0], StreamModel)
	}
	gotLen := binary.BigEndian.Uint32(raw[1:5])
	if int(gotLen) != len(raw)-5 {
		t.Fatalf("big-endian length = %d, want %d", gotLen, len(raw)-5)
	}

	if err := WriteChunk(&buf, []byte("hello ")); err != nil {
		t.Fatalf("WriteChunk 1: %v", err)
	}
	if err := WriteChunk(&buf, []byte("world")); err != nil {
		t.Fatalf("WriteChunk 2: %v", err)
	}
	if err := WriteEOF(&buf); err != nil {
		t.Fatalf("WriteEOF: %v", err)
	}

	r := bytes.NewReader(buf.Bytes())
	st, decoded, err := ReadStreamHeader(r)
	if err != nil {
		t.Fatalf("ReadStreamHeader: %v", err)
	}
	if st != StreamModel || decoded.RequestID != "req-1" || decoded.ConnectorGeneration != 3 {
		t.Fatalf("decoded header mismatch: type=0x%02x env=%+v", st, decoded)
	}

	var out bytes.Buffer
	for {
		chunk, err := ReadChunk(r, MaxChunkBytes)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("ReadChunk: %v", err)
		}
		out.Write(chunk)
	}
	if out.String() != "hello world" {
		t.Fatalf("payload = %q, want %q", out.String(), "hello world")
	}

	// Oversized chunk header must be rejected.
	var bad bytes.Buffer
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], MaxChunkBytes+1)
	bad.Write(hdr[:])
	if _, err := ReadChunk(&bad, MaxChunkBytes); err == nil {
		t.Fatal("expected error for oversized chunk")
	}
}

func TestProtocolVersionNegotiationMatrix(t *testing.T) {
	cases := []struct {
		name      string
		req       RegisterRequest
		serverSup []int
		wantVer   int
		wantOK    bool
	}{
		{"v1_v1", RegisterRequest{ProtocolVersion: 1}, []int{1}, 1, true},
		{"v1_newer_cli_supporting_v1", RegisterRequest{ProtocolVersion: 2, SupportedVersions: []int{2, 1}}, []int{1}, 1, true},
		{"newer_api_v1_cli", RegisterRequest{ProtocolVersion: 1}, []int{1, 2}, 1, true},
		{"no_shared_version", RegisterRequest{ProtocolVersion: 3, SupportedVersions: []int{3, 4}}, []int{1}, 0, false},
	}
	for _, tc := range cases {
		ver, ok := NegotiateVersion(tc.req, tc.serverSup)
		if ver != tc.wantVer || ok != tc.wantOK {
			t.Errorf("%s: got (%d, %t), want (%d, %t)", tc.name, ver, ok, tc.wantVer, tc.wantOK)
		}
	}
}

func TestSanitizedConnectorOmitsPeerMetadata(t *testing.T) {
	rec := ConnectorRecord{
		ID:           "conn-1",
		OwnerUserID:  "user-1",
		DeviceName:   "workstation",
		Connected:    true,
		Healthy:      true,
		OwnerPodID:   "pod-secret-id",
		OwnerPeerURL: "http://10.42.0.9:8079",
		Capacity:     2,
	}
	b, err := json.Marshal(rec.Sanitize())
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, forbidden := range []string{"pod-secret-id", "10.42.0.9", "owner_peer_url", "owner_pod_id"} {
		if strings.Contains(s, forbidden) {
			t.Fatalf("sanitized connector leaked %q: %s", forbidden, s)
		}
	}
}
