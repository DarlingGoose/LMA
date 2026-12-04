package apiserver

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DarlingGoose/lma/internal/authz"
	"github.com/DarlingGoose/lma/internal/tunnel"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/hashicorp/yamux"
)

type fakeCLIConnector struct {
	ws      *websocket.Conn
	session *yamux.Session
	gen     int64
	cancel  context.CancelFunc
}

func dialFakeCLI(
	t *testing.T,
	baseHTTPURL, token, connectorID string,
	reg tunnel.RegisterRequest,
	handler func(streamType byte, env tunnel.StreamEnvelope, body []byte, stream *yamux.Stream),
) (*fakeCLIConnector, tunnel.RegisterResponse, error) {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(baseHTTPURL, "http") + "/v1/connectors/tunnel"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+token)
	ws, resp, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		if resp != nil {
			return nil, tunnel.RegisterResponse{}, fmt.Errorf("ws dial status %d: %w", resp.StatusCode, err)
		}
		return nil, tunnel.RegisterResponse{}, err
	}
	if reg.Type == "" {
		reg.Type = "register"
	}
	if reg.ConnectorID == "" {
		reg.ConnectorID = connectorID
	}
	if err := ws.WriteJSON(reg); err != nil {
		_ = ws.Close()
		return nil, tunnel.RegisterResponse{}, err
	}
	var ack tunnel.RegisterResponse
	if err := ws.ReadJSON(&ack); err != nil {
		_ = ws.Close()
		return nil, tunnel.RegisterResponse{}, err
	}
	if ack.Type != "registered" {
		_ = ws.Close()
		return nil, ack, nil
	}

	ycfg := yamux.DefaultConfig()
	ycfg.LogOutput = io.Discard
	ysess, err := yamux.Client(tunnel.NewWSConn(ws), ycfg)
	if err != nil {
		_ = ws.Close()
		return nil, ack, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	cli := &fakeCLIConnector{ws: ws, session: ysess, gen: ack.ConnectorGeneration, cancel: cancel}

	go func() {
		for {
			stream, err := ysess.AcceptStream()
			if err != nil {
				return
			}
			go func(s *yamux.Stream) {
				defer s.Close()
				st, env, err := tunnel.ReadStreamHeader(s)
				if err != nil {
					return
				}
				var reqBody bytes.Buffer
				for {
					chunk, err := tunnel.ReadChunk(s, tunnel.MaxChunkBytes)
					if err == io.EOF {
						break
					}
					if err != nil {
						return
					}
					reqBody.Write(chunk)
				}
				if handler != nil {
					handler(st, env, reqBody.Bytes(), s)
				}
			}(stream)
		}
	}()
	go func() {
		<-ctx.Done()
		_ = ysess.Close()
		_ = ws.Close()
	}()
	return cli, ack, nil
}

func (c *fakeCLIConnector) sendHeartbeat(gen int64, seq uint64, healthy bool) (tunnel.StreamEnvelope, error) {
	stream, err := c.session.OpenStream()
	if err != nil {
		return tunnel.StreamEnvelope{}, err
	}
	defer stream.Close()
	if err := tunnel.WriteStreamHeader(stream, tunnel.StreamHeartbeat, tunnel.StreamEnvelope{
		RequestID:           uuid.NewString(),
		ConnectorGeneration: gen,
	}); err != nil {
		return tunnel.StreamEnvelope{}, err
	}
	hbBytes, _ := json.Marshal(tunnel.HeartbeatPayload{
		ConnectorGeneration: gen,
		Sequence:            seq,
		Timestamp:           time.Now().UTC(),
		Healthy:             healthy,
	})
	if err := tunnel.WriteChunk(stream, hbBytes); err != nil {
		return tunnel.StreamEnvelope{}, err
	}
	if err := tunnel.WriteEOF(stream); err != nil {
		return tunnel.StreamEnvelope{}, err
	}
	_, respEnv, err := tunnel.ReadStreamHeader(stream)
	return respEnv, err
}

func (c *fakeCLIConnector) close() {
	if c != nil && c.cancel != nil {
		c.cancel()
	}
}

func startTunnelPod(t *testing.T, dsn, podID, sessionSecret, peerSecret string, leaseTTL time.Duration) (*Runtime, string) {
	t.Helper()
	port := freePort(t)
	origin, _ := url.Parse("https://lma.darlinggoose.com")
	peerURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	rt, err := Build(ctx, Config{
		Listen:            fmt.Sprintf("0.0.0.0:%d", port),
		Port:              port,
		PublicURL:         origin,
		DSN:               dsn,
		RBACDatabase:      "lma_rbac",
		OAuthDatabase:     "lma_oauth",
		SessionSecret:     sessionSecret,
		PeerSecret:        peerSecret,
		PodID:             podID,
		PeerURL:           peerURL,
		HeartbeatInterval: 200 * time.Millisecond,
		LeaseTTL:          leaseTTL,
		RegistrationMode:  RegistrationModeOpen,
		Logger:            slog.New(slog.NewJSONHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatalf("Build pod %s: %v", podID, err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	go func() { _ = rt.Server.Run(ctx) }()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(peerURL + "/readyz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return rt, peerURL
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("pod %s did not become ready", podID)
	return nil, ""
}

func registerUserAndDevice(t *testing.T, rt *Runtime, baseURL, username, password string) (string, string, string, []*http.Cookie) {
	t.Helper()
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	regBody, _ := json.Marshal(map[string]string{"username": username, "password": password})
	req, _ := http.NewRequest(http.MethodPost, baseURL+"/user/register", bytes.NewReader(regBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://lma.darlinggoose.com")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		t.Fatalf("register %s status = %d", username, resp.StatusCode)
	}

	loginReq, _ := http.NewRequest(http.MethodPost, baseURL+"/user/login", bytes.NewReader(regBody))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("Origin", "https://lma.darlinggoose.com")
	loginResp, err := client.Do(loginReq)
	if err != nil {
		t.Fatal(err)
	}
	cookies := loginResp.Cookies()
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK || len(cookies) == 0 {
		t.Fatalf("login %s status = %d", username, loginResp.StatusCode)
	}

	u, err := rt.Users.GetUserByUsername(context.Background(), username)
	if err != nil {
		t.Fatal(err)
	}

	// Issue a real device token via PKCE authorize + token exchange.
	verifier := strings.Repeat("v", 43)
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	redirectURI := "http://127.0.0.1:49999/callback"
	authQuery := url.Values{
		"client_id": {"lma-cli"}, "code_challenge": {challenge},
		"state": {strings.Repeat("s", 32)}, "redirect_uri": {redirectURI},
	}.Encode()

	getReq, _ := http.NewRequest(http.MethodGet, baseURL+"/v1/auth/cli/authorize?"+authQuery, nil)
	for _, c := range cookies {
		getReq.AddCookie(c)
	}
	getResp, err := client.Do(getReq)
	if err != nil {
		t.Fatal(err)
	}
	htmlBytes, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	reqID := extractInputValue(t, string(htmlBytes), "request_id")
	csrf := extractInputValue(t, string(htmlBytes), "csrf")

	form := url.Values{"request_id": {reqID}, "csrf": {csrf}, "decision": {"allow"}}
	postReq, _ := http.NewRequest(http.MethodPost, baseURL+"/v1/auth/cli/authorize", strings.NewReader(form.Encode()))
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postReq.Header.Set("Origin", "https://lma.darlinggoose.com")
	for _, c := range cookies {
		postReq.AddCookie(c)
	}
	postResp, err := client.Do(postReq)
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := url.Parse(postResp.Header.Get("Location"))
	postResp.Body.Close()

	tokPayload, _ := json.Marshal(map[string]string{"code": loc.Query().Get("code"), "code_verifier": verifier, "redirect_uri": redirectURI})
	tokResp, err := client.Post(baseURL+"/v1/auth/cli/token", "application/json", bytes.NewReader(tokPayload))
	if err != nil {
		t.Fatal(err)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ConnectorID string `json:"connector_id"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&tok)
	tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusOK || tok.ConnectorID == "" {
		t.Fatalf("token exchange failed: status=%d", tokResp.StatusCode)
	}
	return u.ID, tok.ConnectorID, tok.AccessToken, cookies
}

func TestTwoPodTunnelStreamingCancellationCapacityAndRevocation(t *testing.T) {
	dsn := startTempMariaDB(t)
	sessionSecret := strings.Repeat("s", 48)
	peerSecret := strings.Repeat("p", 48)

	podA, urlA := startTunnelPod(t, dsn, "pod-a", sessionSecret, peerSecret, 2*time.Second)
	podB, urlB := startTunnelPod(t, dsn, "pod-b", sessionSecret, peerSecret, 2*time.Second)

	aliceID, aliceConnID, aliceToken, aliceCookies := registerUserAndDevice(t, podA, urlA, "alice_t", "AliceStrongPass!2026")
	bobID, _, _, bobCookies := registerUserAndDevice(t, podA, urlA, "bob_t", "BobStrongPass!2026")

	// 1. Compatibility matrix: unsupported protocol version rejected without partial registration.
	_, badAck, err := dialFakeCLI(t, urlA, aliceToken, aliceConnID, tunnel.RegisterRequest{
		ProtocolVersion:   99,
		SupportedVersions: []int{99},
	}, nil)
	if err != nil {
		t.Fatalf("dial unsupported version: %v", err)
	}
	if badAck.Type != "error" || badAck.ErrorCode != tunnel.ErrCodeProtocolUnsupported {
		t.Fatalf("unsupported version ack = %+v, want protocol_unsupported", badAck)
	}

	// 2. Connect Alice's CLI to Pod A with capacity=1 and streaming + cancellation support.
	var canceledOnCLI atomic.Bool
	holdCh := make(chan struct{})
	inFlightCh := make(chan struct{}, 2)

	cliA, ackA, err := dialFakeCLI(t, urlA, aliceToken, aliceConnID, tunnel.RegisterRequest{
		ProtocolVersion:   2,
		SupportedVersions: []int{2, 1}, // newer CLI supporting v1
		DeviceName:        "alice-rig",
		ClientVersion:     "0.1.0-test",
		Capacity:          1,
		Capabilities: tunnel.Capabilities{
			Services: []string{"ollama", "mcp"},
			Ollama:   &tunnel.OllamaCapability{Version: "0.6.0", Healthy: true, Capacity: 1, Models: []tunnel.ModelInfo{{Name: "llama3.2"}}},
		},
	}, func(st byte, env tunnel.StreamEnvelope, body []byte, s *yamux.Stream) {
		switch env.TargetID {
		case "/stream":
			_ = tunnel.WriteStreamHeader(s, st, tunnel.StreamEnvelope{RequestID: env.RequestID, ConnectorGeneration: env.ConnectorGeneration, StatusCode: http.StatusOK, ContentType: "text/plain"})
			for _, part := range []string{"chunk-1:", string(body), ":chunk-2"} {
				_ = tunnel.WriteChunk(s, []byte(part))
				time.Sleep(15 * time.Millisecond)
			}
			_ = tunnel.WriteEOF(s)
		case "/cancel":
			streamCtx, stop := tunnel.ContextForStream(context.Background(), s)
			defer stop()
			_ = tunnel.WriteStreamHeader(s, st, tunnel.StreamEnvelope{RequestID: env.RequestID, ConnectorGeneration: env.ConnectorGeneration, StatusCode: http.StatusOK, ContentType: "text/plain"})
			_ = tunnel.WriteChunk(s, []byte("first-chunk"))
			// Keep streaming until the server closes the stream on cancellation.
			for i := 0; i < 100; i++ {
				select {
				case <-streamCtx.Done():
					canceledOnCLI.Store(true)
					return
				case <-time.After(25 * time.Millisecond):
					if err := tunnel.WriteChunk(s, []byte("more")); err != nil {
						canceledOnCLI.Store(true)
						return
					}
				}
			}
		case "/hold":
			inFlightCh <- struct{}{}
			<-holdCh
			_ = tunnel.WriteStreamHeader(s, st, tunnel.StreamEnvelope{RequestID: env.RequestID, ConnectorGeneration: env.ConnectorGeneration, StatusCode: http.StatusOK})
			_ = tunnel.WriteChunk(s, []byte("released"))
			_ = tunnel.WriteEOF(s)
		}
	})
	if err != nil {
		t.Fatalf("dialFakeCLI on Pod A: %v", err)
	}
	defer cliA.close()
	if ackA.ProtocolVersion != 1 || ackA.ConnectorGeneration != 1 {
		t.Fatalf("unexpected handshake ack: %+v", ackA)
	}

	// 3. Unknown stream type 0x7f fails only that stream without crashing the session.
	badStream, err := cliA.session.OpenStream()
	if err != nil {
		t.Fatalf("OpenStream unknown: %v", err)
	}
	_ = tunnel.WriteStreamHeader(badStream, 0x7f, tunnel.StreamEnvelope{RequestID: "unk-1", ConnectorGeneration: ackA.ConnectorGeneration})
	_, unkResp, err := tunnel.ReadStreamHeader(badStream)
	badStream.Close()
	if err != nil || unkResp.ErrorCode != tunnel.ErrCodeProtocolUnsupported {
		t.Fatalf("unknown stream type response: %+v, err=%v", unkResp, err)
	}

	// 4. Browser status API & SSE on Pod B return sanitized connector without peer URL/pod ID.
	client := &http.Client{Timeout: 5 * time.Second}
	listReq, _ := http.NewRequest(http.MethodGet, urlB+"/v1/connectors", nil)
	for _, c := range aliceCookies {
		listReq.AddCookie(c)
	}
	listResp, err := client.Do(listReq)
	if err != nil {
		t.Fatal(err)
	}
	listBody, _ := io.ReadAll(listResp.Body)
	listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || !strings.Contains(string(listBody), aliceConnID) || !strings.Contains(string(listBody), "alice-rig") {
		t.Fatalf("GET /v1/connectors on Pod B: status=%d body=%s", listResp.StatusCode, string(listBody))
	}
	if strings.Contains(string(listBody), "pod-a") || strings.Contains(string(listBody), urlA) {
		t.Fatalf("GET /v1/connectors leaked internal peer metadata: %s", string(listBody))
	}

	// SSE snapshot on Pod B delivers sanitized event.
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, urlB+"/v1/connectors/events", nil)
	for _, c := range aliceCookies {
		sseReq.AddCookie(c)
	}
	sseResp, err := client.Do(sseReq)
	if err != nil {
		t.Fatalf("SSE /v1/connectors/events: %v", err)
	}
	sc := bufio.NewScanner(sseResp.Body)
	var sseLines []string
	for sc.Scan() {
		line := sc.Text()
		sseLines = append(sseLines, line)
		if strings.HasPrefix(line, "data: ") {
			break
		}
	}
	sseResp.Body.Close()
	sseText := strings.Join(sseLines, "\n")
	if !strings.Contains(sseText, "event: connectors.snapshot") || !strings.Contains(sseText, aliceConnID) || strings.Contains(sseText, "pod-a") {
		t.Fatalf("unexpected SSE output: %s", sseText)
	}

	// Bob cannot view Alice's connector.
	bobGetReq, _ := http.NewRequest(http.MethodGet, urlB+"/v1/connectors/"+aliceConnID, nil)
	for _, c := range bobCookies {
		bobGetReq.AddCookie(c)
	}
	bobGetResp, err := client.Do(bobGetReq)
	if err != nil {
		t.Fatal(err)
	}
	bobGetResp.Body.Close()
	if bobGetResp.StatusCode != http.StatusForbidden {
		t.Fatalf("bob GET alice connector status = %d, want 403", bobGetResp.StatusCode)
	}

	// 5. Streamed request through Pod B -> Pod A -> CLI on Pod A.
	var gotBuf bytes.Buffer
	var gotStatus int
	err = podB.Hub.RouteStream(
		context.Background(),
		tunnel.RouteRequest{
			ConnectorID: aliceConnID,
			Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: aliceID},
			Action:      authz.ModelUse,
			StreamType:  tunnel.StreamModel,
			Envelope:    tunnel.StreamEnvelope{Service: "ollama", TargetID: "/stream", Method: "POST"},
			Body:        []byte("hello-cross-pod"),
		},
		func(env tunnel.StreamEnvelope) error {
			gotStatus = env.StatusCode
			return nil
		},
		func(chunk []byte) error {
			gotBuf.Write(chunk)
			return nil
		},
	)
	if err != nil || gotStatus != http.StatusOK || gotBuf.String() != "chunk-1:hello-cross-pod:chunk-2" {
		t.Fatalf("cross-pod stream: err=%v status=%d body=%q", err, gotStatus, gotBuf.String())
	}

	// 6. Cross-pod cancellation propagates from Pod B -> Pod A -> CLI yamux stream.
	cancelCtx, cancelReq := context.WithCancel(context.Background())
	err = podB.Hub.RouteStream(
		cancelCtx,
		tunnel.RouteRequest{
			ConnectorID: aliceConnID,
			Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: aliceID},
			Action:      authz.ModelUse,
			StreamType:  tunnel.StreamModel,
			Envelope:    tunnel.StreamEnvelope{Service: "ollama", TargetID: "/cancel", Method: "POST"},
		},
		nil,
		func(chunk []byte) error {
			if string(chunk) == "first-chunk" {
				cancelReq()
			}
			return nil
		},
	)
	if !tunnel.IsCode(err, tunnel.ErrCodeCancelled) {
		t.Fatalf("cross-pod cancel err = %v, want cancelled", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !canceledOnCLI.Load() {
		time.Sleep(20 * time.Millisecond)
	}
	if !canceledOnCLI.Load() {
		t.Fatal("CLI stream did not observe cancellation")
	}

	// 7. Cross-user isolation & ungranted AppPrincipal rejected.
	if err := podB.Hub.RouteStream(
		context.Background(),
		tunnel.RouteRequest{
			ConnectorID: aliceConnID,
			Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: bobID},
			Action:      authz.ModelUse,
			StreamType:  tunnel.StreamModel,
			Envelope:    tunnel.StreamEnvelope{Service: "ollama", TargetID: "/stream"},
		},
		nil, nil,
	); !tunnel.IsCode(err, tunnel.ErrCodeForbidden) {
		t.Fatalf("bob routing to alice connector: err=%v, want forbidden", err)
	}
	if err := podB.Hub.RouteStream(
		context.Background(),
		tunnel.RouteRequest{
			ConnectorID: aliceConnID,
			Actor:       authz.Principal{Kind: authz.AppPrincipal, UserID: aliceID, AppID: "jpn-learning"},
			Action:      authz.ModelUse,
			StreamType:  tunnel.StreamModel,
			Envelope:    tunnel.StreamEnvelope{Service: "ollama", TargetID: "/stream"},
		},
		nil, nil,
	); !tunnel.IsCode(err, tunnel.ErrCodeForbidden) {
		t.Fatalf("ungranted app routing to alice connector: err=%v, want forbidden", err)
	}

	// 8. Bounded concurrency: capacity=1 rejects 2nd concurrent request with connector_busy.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = podB.Hub.RouteStream(
			context.Background(),
			tunnel.RouteRequest{
				ConnectorID: aliceConnID,
				Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: aliceID},
				Action:      authz.ModelUse,
				StreamType:  tunnel.StreamModel,
				Envelope:    tunnel.StreamEnvelope{Service: "ollama", TargetID: "/hold"},
			},
			nil, nil,
		)
	}()
	<-inFlightCh
	busyErr := podB.Hub.RouteStream(
		context.Background(),
		tunnel.RouteRequest{
			ConnectorID: aliceConnID,
			Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: aliceID},
			Action:      authz.ModelUse,
			StreamType:  tunnel.StreamModel,
			Envelope:    tunnel.StreamEnvelope{Service: "ollama", TargetID: "/stream"},
		},
		nil, nil,
	)
	close(holdCh)
	wg.Wait()
	if !tunnel.IsCode(busyErr, tunnel.ErrCodeConnectorBusy) {
		t.Fatalf("2nd concurrent request err = %v, want connector_busy", busyErr)
	}

	// 9. Duplicate reconnect to Pod B increments generation to 2; stale heartbeat from gen 1 is rejected.
	cliB, ackB, err := dialFakeCLI(t, urlB, aliceToken, aliceConnID, tunnel.RegisterRequest{
		ProtocolVersion: 1,
		DeviceName:      "alice-rig",
		Capacity:        2,
	}, func(st byte, env tunnel.StreamEnvelope, body []byte, s *yamux.Stream) {
		_ = tunnel.WriteStreamHeader(s, st, tunnel.StreamEnvelope{RequestID: env.RequestID, ConnectorGeneration: env.ConnectorGeneration, StatusCode: http.StatusOK})
		_ = tunnel.WriteChunk(s, []byte("from-gen-2"))
		_ = tunnel.WriteEOF(s)
	})
	if err != nil {
		t.Fatalf("reconnect on Pod B: %v", err)
	}
	defer cliB.close()
	if ackB.ConnectorGeneration != 2 {
		t.Fatalf("reconnect generation = %d, want 2", ackB.ConnectorGeneration)
	}

	// Stale generation heartbeat on cliB (sending gen 1) must be rejected.
	staleHB, err := cliB.sendHeartbeat(1, 1, true)
	if err != nil || staleHB.ErrorCode != tunnel.ErrCodeForbidden {
		t.Fatalf("stale generation heartbeat: resp=%+v err=%v", staleHB, err)
	}
	// Current generation heartbeat succeeds.
	okHB, err := cliB.sendHeartbeat(2, 1, true)
	if err != nil || okHB.StatusCode != http.StatusOK {
		t.Fatalf("valid heartbeat: resp=%+v err=%v", okHB, err)
	}

	// Routing from Pod A now forwards to Pod B (generation 2).
	var gen2Out bytes.Buffer
	err = podA.Hub.RouteStream(
		context.Background(),
		tunnel.RouteRequest{
			ConnectorID: aliceConnID,
			Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: aliceID},
			Action:      authz.ModelUse,
			StreamType:  tunnel.StreamModel,
			Envelope:    tunnel.StreamEnvelope{Service: "ollama", TargetID: "/stream"},
		},
		nil,
		func(chunk []byte) error {
			gen2Out.Write(chunk)
			return nil
		},
	)
	if err != nil || gen2Out.String() != "from-gen-2" {
		t.Fatalf("gen2 route from Pod A: err=%v out=%q", err, gen2Out.String())
	}

	// 10. Stale heartbeat expiry excludes connector from routing within LeaseTTL (2s) without needing Pod B to disconnect.
	time.Sleep(2200 * time.Millisecond)
	staleErr := podA.Hub.RouteStream(
		context.Background(),
		tunnel.RouteRequest{
			ConnectorID: aliceConnID,
			Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: aliceID},
			Action:      authz.ModelUse,
			StreamType:  tunnel.StreamModel,
			Envelope:    tunnel.StreamEnvelope{Service: "ollama", TargetID: "/stream"},
		},
		nil, nil,
	)
	if !tunnel.IsCode(staleErr, tunnel.ErrCodeConnectorOffline) {
		t.Fatalf("stale lease route err = %v, want connector_offline", staleErr)
	}

	// Refresh lease via heartbeat, then revoke device via /v1/devices on Pod A.
	cliC, _, err := dialFakeCLI(t, urlB, aliceToken, aliceConnID, tunnel.RegisterRequest{ProtocolVersion: 1, Capacity: 2}, nil)
	if err != nil {
		t.Fatalf("dial before revoke: %v", err)
	}
	defer cliC.close()

	delReq, _ := http.NewRequest(http.MethodDelete, urlA+"/v1/devices?id="+aliceConnID, nil)
	delReq.Header.Set("Origin", "https://lma.darlinggoose.com")
	for _, c := range aliceCookies {
		delReq.AddCookie(c)
	}
	delResp, err := client.Do(delReq)
	if err != nil {
		t.Fatal(err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusNoContent {
		t.Fatalf("revoke device status = %d, want 204", delResp.StatusCode)
	}

	// Routing to revoked connector is immediately denied on Pod B.
	revErr := podB.Hub.RouteStream(
		context.Background(),
		tunnel.RouteRequest{
			ConnectorID: aliceConnID,
			Actor:       authz.Principal{Kind: authz.BrowserPrincipal, UserID: aliceID},
			Action:      authz.ModelUse,
			StreamType:  tunnel.StreamModel,
			Envelope:    tunnel.StreamEnvelope{Service: "ollama", TargetID: "/stream"},
		},
		nil, nil,
	)
	if !tunnel.IsCode(revErr, tunnel.ErrCodeForbidden) {
		t.Fatalf("revoked route err = %v, want forbidden", revErr)
	}

	// Reconnecting with the revoked token must fail with 401.
	if _, _, err := dialFakeCLI(t, urlA, aliceToken, aliceConnID, tunnel.RegisterRequest{ProtocolVersion: 1}, nil); err == nil {
		t.Fatal("revoked connector was allowed to reconnect")
	}
}
