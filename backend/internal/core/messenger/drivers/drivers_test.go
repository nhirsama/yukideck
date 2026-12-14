package drivers_test

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"yukideck/internal/core/messenger"
	"yukideck/internal/core/messenger/drivers"
)

func TestIsBlockedIPAndSafeDialer(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"127.255.255.254",
		"::1",
		"::ffff:127.0.0.1",
		"::ffff:10.0.0.1",
		"::ffff:169.254.169.254",
		"10.0.0.1",
		"172.16.0.1",
		"172.31.255.254",
		"192.168.1.1",
		"169.254.169.254",
		"fe80::1",
		"fc00::1",
		"fd12:3456:789a::1",
		"100.64.0.1",
		"100.100.100.200",
		"0.0.0.0",
		"0.0.0.1",
		"::",
		"198.18.0.1",
		"224.0.0.1",
		"240.0.0.1",
		"255.255.255.255",
		"64:ff9b::127.0.0.1",
	}
	for _, raw := range blocked {
		ip := netip.MustParseAddr(raw)
		if !drivers.IsBlockedIP(ip) {
			t.Errorf("expected IP %s to be blocked", raw)
		}
	}

	allowed := []string{
		"1.1.1.1",
		"8.8.8.8",
		"93.184.216.34",
		"2606:4700:4700::1111",
	}
	for _, raw := range allowed {
		ip := netip.MustParseAddr(raw)
		if drivers.IsBlockedIP(ip) {
			t.Errorf("expected public IP %s to be allowed", raw)
		}
	}

	// Verify SafeDialer blocks actual TCP connection to a loopback listener before connect(2).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	defer ln.Close()

	dialer := drivers.SafeDialer(2 * time.Second)
	conn, err := dialer.DialContext(context.Background(), "tcp", ln.Addr().String())
	if err == nil {
		_ = conn.Close()
		t.Fatalf("expected SafeDialer to block loopback %s", ln.Addr().String())
	}
	if !errors.Is(err, drivers.ErrBlockedAddress) || !messenger.IsPermanentError(err) {
		t.Fatalf("expected PermanentError wrapping ErrBlockedAddress, got %v", err)
	}
}

func TestWebhookDriverValidateAndMask(t *testing.T) {
	d := drivers.NewWebhookDriver(5 * time.Second)

	if info := d.Info(); info.Type != "webhook" || !info.Supports(messenger.CapOutbound) || info.Supports(messenger.CapInbound) {
		t.Fatalf("unexpected webhook driver info: %+v", info)
	}

	// Reject non-HTTPS URLs, spaces, methods, headers, and malformed JSON templates.
	badCases := []struct {
		name string
		cfg  map[string]any
	}{
		{"missing url", map[string]any{}},
		{"plain http rejected", map[string]any{"url": "http://example.com/hook"}},
		{"ftp scheme", map[string]any{"url": "ftp://example.com/hook"}},
		{"url with space", map[string]any{"url": "https://example.com/a b"}},
		{"too many placeholders", map[string]any{"url": "https://example.com/hook", "body_template": `{"a":"` + strings.Repeat("{{content}}", 40) + `"}`}},
		{"bad method", map[string]any{"url": "https://example.com/hook", "method": "DELETE"}},
		{"bad content type", map[string]any{"url": "https://example.com/hook", "content_type": "invalid/type/extra"}},
		{"bad header line", map[string]any{"url": "https://example.com/hook", "headers": "NoColonHere"}},
		{"host header override", map[string]any{"url": "https://example.com/hook", "headers": "Host: evil.com"}},
		{"invalid json template", map[string]any{"url": "https://example.com/hook", "body_template": `{"broken": "{{title}}"`}},
	}
	for _, tc := range badCases {
		if _, err := d.ValidateAndMergeConfig(nil, tc.cfg); err == nil {
			t.Errorf("expected validation error for %s", tc.name)
		}
	}

	// Create valid config with headers and template.
	merged, err := d.ValidateAndMergeConfig(nil, map[string]any{
		"url":           "https://example.com/hook",
		"method":        "post",
		"content_type":  "application/json",
		"headers":       "Authorization: Bearer topsecret\nX-Custom: val-1",
		"body_template": `{"msg_type":"text","content":{"text":"{{text}}"}}`,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if merged["method"] != "POST" {
		t.Fatalf("expected normalized POST, got %v", merged["method"])
	}

	masked := d.MaskConfig(merged)
	if masked["has_headers"] != true {
		t.Fatalf("expected has_headers=true, got %+v", masked)
	}
	if strings.Contains(masked["headers_masked"].(string), "topsecret") {
		t.Fatalf("headers_masked leaked secret value: %v", masked["headers_masked"])
	}
	if !strings.Contains(masked["headers_masked"].(string), "Authorization: ****") {
		t.Fatalf("expected masked header name, got %v", masked["headers_masked"])
	}

	// Update leaving headers empty preserves existing headers.
	preserved, err := d.ValidateAndMergeConfig(merged, map[string]any{
		"url":           "https://example.com/hook2",
		"method":        "POST",
		"headers":       "",
		"body_template": "",
	})
	if err != nil {
		t.Fatalf("unexpected error on preserve: %v", err)
	}
	if !strings.Contains(preserved["headers"].(string), "topsecret") {
		t.Fatalf("expected existing headers preserved, got %q", preserved["headers"])
	}
	if preserved["body_template"] != "" {
		t.Fatalf("expected body_template cleared, got %q", preserved["body_template"])
	}

	// Explicit clear_headers clears saved headers.
	cleared, err := d.ValidateAndMergeConfig(merged, map[string]any{
		"url":           "https://example.com/hook2",
		"clear_headers": true,
	})
	if err != nil {
		t.Fatalf("unexpected error on clear: %v", err)
	}
	if cleared["headers"] != "" {
		t.Fatalf("expected headers cleared, got %q", cleared["headers"])
	}
}

func TestWebhookDriverSendVariantsAndSSRF(t *testing.T) {
	t.Run("default_client_blocks_loopback_ssrf", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		// Default driver uses SafeDialer — must reject 127.0.0.1 at dial layer.
		d := drivers.NewWebhookDriver(5 * time.Second)
		err := d.Send(context.Background(), map[string]any{
			"url":    srv.URL + "/hook",
			"method": "POST",
		}, messenger.Message{Content: "ssrf test"})
		if err == nil || !errors.Is(err, drivers.ErrBlockedAddress) || !messenger.IsPermanentError(err) {
			t.Fatalf("expected PermanentError wrapping ErrBlockedAddress, got %v", err)
		}
	})

	t.Run("rejects_http_scheme_and_http_redirect", func(t *testing.T) {
		d := drivers.NewWebhookDriver(5 * time.Second)
		err := d.Send(context.Background(), map[string]any{
			"url":    "http://example.com/hook",
			"method": "POST",
		}, messenger.Message{Content: "hi"})
		if err == nil || !messenger.IsPermanentError(err) {
			t.Fatalf("expected PermanentError for http://, got %v", err)
		}

		// Redirect from https:// -> http:// must be rejected by CheckRedirect.
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://example.com/downgrade", http.StatusFound)
		}))
		defer srv.Close()

		// Use test server's TLS client (so loopback dial succeeds) while keeping WebhookDriver's CheckRedirect.
		testClient := srv.Client()
		testClient.CheckRedirect = d.HTTPClient.CheckRedirect
		dWithTestTLS := &drivers.WebhookDriver{HTTPClient: testClient}
		err = dWithTestTLS.Send(context.Background(), map[string]any{
			"url":    srv.URL + "/start",
			"method": "POST",
		}, messenger.Message{Content: "hi"})
		if err == nil || !messenger.IsPermanentError(err) {
			t.Fatalf("expected PermanentError on https->http redirect, got %v", err)
		}
	})

	t.Run("default_json_and_custom_headers", func(t *testing.T) {
		var gotMethod, gotCT, gotAuth, gotBody string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotMethod = r.Method
			gotCT = r.Header.Get("Content-Type")
			gotAuth = r.Header.Get("Authorization")
			b, _ := io.ReadAll(r.Body)
			gotBody = string(b)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		d := &drivers.WebhookDriver{HTTPClient: srv.Client()}
		cfg := map[string]any{
			"url":     srv.URL + "/notify",
			"method":  "POST",
			"headers": "Authorization: Bearer my-secret",
		}
		if err := d.Send(context.Background(), cfg, messenger.Message{Title: "提醒", Content: "喝水"}); err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		if gotMethod != http.MethodPost || gotCT != "application/json" || gotAuth != "Bearer my-secret" {
			t.Fatalf("unexpected request meta: method=%q ct=%q auth=%q", gotMethod, gotCT, gotAuth)
		}
		var payload map[string]string
		if err := json.Unmarshal([]byte(gotBody), &payload); err != nil {
			t.Fatalf("invalid json body %q: %v", gotBody, err)
		}
		if payload["title"] != "提醒" || payload["content"] != "喝水" {
			t.Fatalf("unexpected json payload: %+v", payload)
		}
	})

	t.Run("json_template_escapes_quotes_and_newlines", func(t *testing.T) {
		var gotBody []byte
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotBody, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()

		d := &drivers.WebhookDriver{HTTPClient: srv.Client()}
		cfg := map[string]any{
			"url":           srv.URL,
			"method":        "POST",
			"content_type":  "application/json; charset=utf-8",
			"body_template": `{"title":"{{title}}","body":"{{content}}","combined":"{{text}}"}`,
		}
		err := d.Send(context.Background(), cfg, messenger.Message{
			Title:   `Alert "prod"`,
			Content: "line 1\nline \"2\" \\ end",
		})
		if err != nil {
			t.Fatalf("Send failed: %v", err)
		}
		var out map[string]string
		if err := json.Unmarshal(gotBody, &out); err != nil {
			t.Fatalf("rendered template is not valid JSON (%s): %v", string(gotBody), err)
		}
		if out["title"] != `Alert "prod"` || out["body"] != "line 1\nline \"2\" \\ end" {
			t.Fatalf("unexpected decoded JSON values: %+v", out)
		}
		if out["combined"] != "Alert \"prod\"\n\nline 1\nline \"2\" \\ end" {
			t.Fatalf("unexpected combined text: %q", out["combined"])
		}
	})

	t.Run("get_with_url_placeholders_and_default_query", func(t *testing.T) {
		var gotRawPath, gotQuery string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotRawPath = r.URL.EscapedPath()
			gotQuery = r.URL.RawQuery
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		d := &drivers.WebhookDriver{HTTPClient: srv.Client()}
		cfg := map[string]any{
			"url":    srv.URL + "/key/{{title}}/{{content}}?group=daily&summary={{text}}",
			"method": "GET",
		}
		if err := d.Send(context.Background(), cfg, messenger.Message{Title: "Hello World", Content: "a/b"}); err != nil {
			t.Fatalf("Send GET placeholder failed: %v", err)
		}
		if gotRawPath != "/key/Hello%20World/a%2Fb" {
			t.Fatalf("unexpected escaped path: %q", gotRawPath)
		}
		if !strings.Contains(gotQuery, "group=daily") || !strings.Contains(gotQuery, "summary=") {
			t.Fatalf("unexpected query: %q", gotQuery)
		}

		cfg2 := map[string]any{
			"url":    srv.URL + "/push?token=abc",
			"method": "GET",
		}
		if err := d.Send(context.Background(), cfg2, messenger.Message{Title: "T", Content: "C"}); err != nil {
			t.Fatalf("Send plain GET failed: %v", err)
		}
		if !strings.Contains(gotQuery, "token=abc") || !strings.Contains(gotQuery, "title=T") || !strings.Contains(gotQuery, "content=C") {
			t.Fatalf("unexpected plain GET query: %q", gotQuery)
		}
	})

	t.Run("error_classification_permanent_vs_retryable", func(t *testing.T) {
		var statusCode int
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(statusCode)
			_, _ = w.Write([]byte("upstream error detail"))
		}))
		defer srv.Close()

		d := &drivers.WebhookDriver{HTTPClient: srv.Client()}
		cfg := map[string]any{"url": srv.URL, "method": "POST"}

		statusCode = http.StatusUnauthorized
		err := d.Send(context.Background(), cfg, messenger.Message{Content: "hi"})
		if err == nil || !messenger.IsPermanentError(err) {
			t.Fatalf("expected PermanentError for 401, got %v", err)
		}

		statusCode = http.StatusTooManyRequests
		err = d.Send(context.Background(), cfg, messenger.Message{Content: "hi"})
		if err == nil || messenger.IsPermanentError(err) {
			t.Fatalf("expected retryable error for 429, got %v", err)
		}

		statusCode = http.StatusBadGateway
		err = d.Send(context.Background(), cfg, messenger.Message{Content: "hi"})
		if err == nil || messenger.IsPermanentError(err) {
			t.Fatalf("expected retryable error for 502, got %v", err)
		}
	})

	t.Run("inbound_unsupported", func(t *testing.T) {
		d := drivers.NewWebhookDriver(5 * time.Second)
		if err := d.SetupInbound(context.Background(), nil, "", ""); !errors.Is(err, messenger.ErrCapabilityUnsupported) {
			t.Fatalf("expected ErrCapabilityUnsupported, got %v", err)
		}
		if _, err := d.ParseInbound(context.Background(), nil, nil, ""); !errors.Is(err, messenger.ErrCapabilityUnsupported) {
			t.Fatalf("expected ErrCapabilityUnsupported, got %v", err)
		}
	})
}

func TestSMTPDriverValidateAndMask(t *testing.T) {
	d := drivers.NewSMTPDriver(5 * time.Second)

	info := d.Info()
	if info.Type != "smtp" || !info.Supports(messenger.CapOutbound) || info.Supports(messenger.CapInbound) {
		t.Fatalf("unexpected smtp driver info: %+v", info)
	}
	for _, f := range info.Fields {
		if f.Key == "port" {
			t.Fatalf("custom port field must not be exposed")
		}
	}

	badCases := []struct {
		name string
		cfg  map[string]any
	}{
		{"missing host", map[string]any{"username": "u", "password": "p", "from": "a@example.com", "to": "b@example.com"}},
		{"host with port", map[string]any{"host": "smtp.example.com:465", "username": "u", "password": "p", "from": "a@example.com", "to": "b@example.com"}},
		{"none encryption forbidden", map[string]any{"host": "smtp.example.com", "encryption": "none", "username": "u", "password": "p", "from": "a@example.com", "to": "b@example.com"}},
		{"missing username", map[string]any{"host": "smtp.example.com", "encryption": "tls", "password": "p", "from": "a@example.com", "to": "b@example.com"}},
		{"missing password", map[string]any{"host": "smtp.example.com", "encryption": "tls", "username": "u", "from": "a@example.com", "to": "b@example.com"}},
		{"bad from", map[string]any{"host": "smtp.example.com", "username": "u", "password": "p", "from": "not-an-email", "to": "b@example.com"}},
		{"bad to", map[string]any{"host": "smtp.example.com", "username": "u", "password": "p", "from": "a@example.com", "to": "bad"}},
		{"crlf in prefix", map[string]any{"host": "smtp.example.com", "username": "u", "password": "p", "from": "a@example.com", "to": "b@example.com", "subject_prefix": "a\r\nb"}},
	}
	for _, tc := range badCases {
		if _, err := d.ValidateAndMergeConfig(nil, tc.cfg); err == nil {
			t.Errorf("expected validation error for %s", tc.name)
		}
	}

	merged, err := d.ValidateAndMergeConfig(nil, map[string]any{
		"host":           "smtp.example.com",
		"encryption":     "STARTTLS",
		"username":       "yuki@example.com",
		"password":       "app-password-1234",
		"from":           "YukiDeck <yuki@example.com>",
		"to":             "a@example.com，b@example.com",
		"subject_prefix": "[YukiDeck]",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if merged["encryption"] != "starttls" || merged["to"] != "a@example.com,b@example.com" {
		t.Fatalf("unexpected normalized smtp config: %+v", merged)
	}
	if _, hasPort := merged["port"]; hasPort {
		t.Fatalf("port should not be stored as customizable field: %+v", merged)
	}

	masked := d.MaskConfig(merged)
	if masked["has_password"] != true || strings.Contains(masked["password_masked"].(string), "password") {
		t.Fatalf("unexpected masked smtp config: %+v", masked)
	}

	// Preserve password when left blank on edit.
	preserved, err := d.ValidateAndMergeConfig(merged, map[string]any{
		"host":       "smtp.example.com",
		"encryption": "tls",
		"username":   "yuki@example.com",
		"from":       "yuki@example.com",
		"to":         "a@example.com",
	})
	if err != nil || preserved["password"] != "app-password-1234" {
		t.Fatalf("expected password preserved, err=%v cfg=%+v", err, preserved)
	}
}

// --- Minimal in-process mock SMTP server supporting TLS, STARTTLS, PLAIN, and LOGIN ---

type mockSMTPServer struct {
	ln           net.Listener
	tlsCfg       *tls.Config
	implicitTLS  bool
	allowSTARTLS bool
	authMechs    string
	authFailCode int // e.g. 535 or 454; 0 = accept

	mu       sync.Mutex
	mailFrom string
	rcptTo   []string
	authUsed string
	authUser string
	authPass string
	rawData  string
	upgraded bool
}

func startMockSMTPServer(t *testing.T, implicitTLS, allowSTARTTLS bool, authMechs string, authFailCode int) (*mockSMTPServer, *tls.Config, string) {
	t.Helper()

	serverCert, clientTLS := generateSelfSignedTLS(t)
	srvTLS := &tls.Config{Certificates: []tls.Certificate{serverCert}}

	var ln net.Listener
	var err error
	if implicitTLS {
		ln, err = tls.Listen("tcp", "127.0.0.1:0", srvTLS)
	} else {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		t.Fatalf("listen mock smtp: %v", err)
	}

	s := &mockSMTPServer{
		ln:           ln,
		tlsCfg:       srvTLS,
		implicitTLS:  implicitTLS,
		allowSTARTLS: allowSTARTTLS,
		authMechs:    authMechs,
		authFailCode: authFailCode,
	}

	go s.serve()
	t.Cleanup(func() { _ = ln.Close() })

	return s, clientTLS, ln.Addr().String()
}

func (s *mockSMTPServer) serve() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		go s.handleConn(conn)
	}
}

func (s *mockSMTPServer) handleConn(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	writeLine := func(line string) {
		_, _ = io.WriteString(conn, line+"\r\n")
	}

	writeLine("220 mock.smtp.local ESMTP ready")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(cmd)

		switch {
		case strings.HasPrefix(upper, "EHLO") || strings.HasPrefix(upper, "HELO"):
			var caps []string
			if s.allowSTARTLS {
				caps = append(caps, "STARTTLS")
			}
			if s.authMechs != "" {
				caps = append(caps, "AUTH "+s.authMechs)
			}
			if len(caps) == 0 {
				writeLine("250 mock.smtp.local")
			} else {
				writeLine("250-mock.smtp.local")
				for i, c := range caps {
					if i == len(caps)-1 {
						writeLine("250 " + c)
					} else {
						writeLine("250-" + c)
					}
				}
			}
		case upper == "STARTTLS":
			writeLine("220 Ready to start TLS")
			tlsConn := tls.Server(conn, s.tlsCfg)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			r = bufio.NewReader(conn)
			s.mu.Lock()
			s.upgraded = true
			s.mu.Unlock()
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			parts := strings.Fields(cmd)
			var b64 string
			if len(parts) >= 3 {
				b64 = parts[2]
			}
			raw, _ := base64.StdEncoding.DecodeString(b64)
			segs := strings.Split(string(raw), "\x00")
			s.mu.Lock()
			s.authUsed = "PLAIN"
			if len(segs) >= 3 {
				s.authUser = segs[1]
				s.authPass = segs[2]
			}
			s.mu.Unlock()
			if s.authFailCode > 0 {
				writeLine(strings.TrimSpace(statusLine(s.authFailCode, "Authentication failed")))
				continue
			}
			writeLine("235 Authentication successful")
		case upper == "AUTH LOGIN":
			writeLine("334 " + base64.StdEncoding.EncodeToString([]byte("Username:")))
			uLine, err := r.ReadString('\n')
			if err != nil {
				return
			}
			uBytes, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(uLine))
			writeLine("334 " + base64.StdEncoding.EncodeToString([]byte("Password:")))
			pLine, err := r.ReadString('\n')
			if err != nil {
				return
			}
			pBytes, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(pLine))
			s.mu.Lock()
			s.authUsed = "LOGIN"
			s.authUser = string(uBytes)
			s.authPass = string(pBytes)
			s.mu.Unlock()
			if s.authFailCode > 0 {
				writeLine(strings.TrimSpace(statusLine(s.authFailCode, "Authentication failed")))
				continue
			}
			writeLine("235 Authentication successful")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			addr := strings.Trim(strings.TrimSpace(cmd[len("MAIL FROM:"):]), "<>")
			s.mu.Lock()
			s.mailFrom = addr
			s.mu.Unlock()
			writeLine("250 OK")
		case strings.HasPrefix(upper, "RCPT TO:"):
			addr := strings.Trim(strings.TrimSpace(cmd[len("RCPT TO:"):]), "<>")
			s.mu.Lock()
			s.rcptTo = append(s.rcptTo, addr)
			s.mu.Unlock()
			writeLine("250 OK")
		case upper == "DATA":
			writeLine("354 End data with <CR><LF>.<CR><LF>")
			var sb strings.Builder
			for {
				dl, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if dl == ".\r\n" || dl == ".\n" {
					break
				}
				sb.WriteString(dl)
			}
			s.mu.Lock()
			s.rawData = sb.String()
			s.mu.Unlock()
			writeLine("250 Queued")
		case upper == "QUIT":
			writeLine("221 Bye")
			return
		default:
			writeLine("250 OK")
		}
	}
}

func statusLine(code int, msg string) string {
	return string([]byte{
		byte('0' + (code/100)%10),
		byte('0' + (code/10)%10),
		byte('0' + code%10),
	}) + " " + msg
}

func generateSelfSignedTLS(t *testing.T) (tls.Certificate, *tls.Config) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "smtp.example.test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"smtp.example.test", "localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return tls.Certificate{
			Certificate: [][]byte{der},
			PrivateKey:  priv,
		}, &tls.Config{
			RootCAs:    pool,
			MinVersion: tls.VersionTLS12,
		}
}

func TestSMTPDriverSendModesAndHardening(t *testing.T) {
	t.Run("default_dialer_blocks_loopback_ssrf", func(t *testing.T) {
		d := drivers.NewSMTPDriver(2 * time.Second)
		err := d.Send(context.Background(), map[string]any{
			"host":       "127.0.0.1",
			"encryption": "tls",
			"username":   "u",
			"password":   "p",
			"from":       "from@example.com",
			"to":         "to@example.com",
		}, messenger.Message{Content: "ssrf"})
		if err == nil || !errors.Is(err, drivers.ErrBlockedAddress) || !messenger.IsPermanentError(err) {
			t.Fatalf("expected PermanentError wrapping ErrBlockedAddress, got %v", err)
		}
	})

	t.Run("rejects_unencrypted_or_missing_credentials_at_send", func(t *testing.T) {
		d := drivers.NewSMTPDriver(2 * time.Second)
		err := d.Send(context.Background(), map[string]any{
			"host":       "smtp.example.test",
			"encryption": "none",
			"username":   "u",
			"password":   "p",
			"from":       "from@example.com",
			"to":         "to@example.com",
		}, messenger.Message{Content: "hi"})
		if err == nil || !messenger.IsPermanentError(err) {
			t.Fatalf("expected PermanentError for encryption=none, got %v", err)
		}

		err = d.Send(context.Background(), map[string]any{
			"host":       "smtp.example.test",
			"encryption": "tls",
			"from":       "from@example.com",
			"to":         "to@example.com",
		}, messenger.Message{Content: "hi"})
		if err == nil || !messenger.IsPermanentError(err) {
			t.Fatalf("expected PermanentError for missing auth credentials, got %v", err)
		}
	})

	t.Run("implicit_tls_locks_port_465_and_sends_utf8", func(t *testing.T) {
		srv, clientTLS, listenAddr := startMockSMTPServer(t, true, false, "PLAIN LOGIN", 0)
		var dialedAddr string
		d := drivers.NewSMTPDriver(5 * time.Second)
		d.TLSConfig = clientTLS
		d.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialedAddr = addr
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, listenAddr)
		}

		cfg := map[string]any{
			"host":           "smtp.example.test",
			"port":           "25", // Must be ignored; locked to 465
			"encryption":     "tls",
			"username":       "yuki@example.com",
			"password":       "s3cr3t",
			"from":           "YukiDeck <yuki@example.com>",
			"to":             "a@example.com, b@example.com",
			"subject_prefix": "[提醒]",
		}
		err := d.Send(context.Background(), cfg, messenger.Message{
			Title:   "开会提醒",
			Content: "第一行内容\n第二行：测试 UTF-8",
		})
		if err != nil {
			t.Fatalf("SMTP TLS send failed: %v", err)
		}
		if dialedAddr != "smtp.example.test:465" {
			t.Fatalf("expected locked port 465, got %q", dialedAddr)
		}

		srv.mu.Lock()
		defer srv.mu.Unlock()
		if srv.authUsed != "PLAIN" || srv.authUser != "yuki@example.com" || srv.authPass != "s3cr3t" {
			t.Fatalf("unexpected auth: %s %s/%s", srv.authUsed, srv.authUser, srv.authPass)
		}
		if srv.mailFrom != "yuki@example.com" || len(srv.rcptTo) != 2 || srv.rcptTo[0] != "a@example.com" || srv.rcptTo[1] != "b@example.com" {
			t.Fatalf("unexpected envelope: from=%q to=%v", srv.mailFrom, srv.rcptTo)
		}

		parsed, err := mail.ReadMessage(strings.NewReader(srv.rawData))
		if err != nil {
			t.Fatalf("parse RFC5322 message: %v\nraw:\n%s", err, srv.rawData)
		}
		dec := new(mime.WordDecoder)
		subj, err := dec.DecodeHeader(parsed.Header.Get("Subject"))
		if err != nil {
			t.Fatalf("decode subject: %v", err)
		}
		if subj != "[提醒] 开会提醒" {
			t.Fatalf("unexpected decoded subject: %q", subj)
		}
		bodyBytes, err := io.ReadAll(quotedprintable.NewReader(parsed.Body))
		if err != nil {
			t.Fatalf("decode qp body: %v", err)
		}
		if !strings.Contains(string(bodyBytes), "第一行内容") || !strings.Contains(string(bodyBytes), "第二行：测试 UTF-8") {
			t.Fatalf("unexpected decoded body: %q", string(bodyBytes))
		}
	})

	t.Run("starttls_locks_port_587_with_login_auth", func(t *testing.T) {
		srv, clientTLS, listenAddr := startMockSMTPServer(t, false, true, "LOGIN", 0)
		var dialedAddr string
		d := drivers.NewSMTPDriver(5 * time.Second)
		d.TLSConfig = clientTLS
		d.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			dialedAddr = addr
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, listenAddr)
		}

		cfg := map[string]any{
			"host":       "smtp.example.test",
			"encryption": "starttls",
			"username":   "user1",
			"password":   "pass1",
			"from":       "from@example.com",
			"to":         "to@example.com",
		}
		if err := d.Send(context.Background(), cfg, messenger.Message{Content: "hello starttls"}); err != nil {
			t.Fatalf("STARTTLS send failed: %v", err)
		}
		if dialedAddr != "smtp.example.test:587" {
			t.Fatalf("expected locked port 587, got %q", dialedAddr)
		}
		srv.mu.Lock()
		defer srv.mu.Unlock()
		if !srv.upgraded {
			t.Fatalf("expected STARTTLS upgrade")
		}
		if srv.authUsed != "LOGIN" || srv.authUser != "user1" || srv.authPass != "pass1" {
			t.Fatalf("unexpected LOGIN auth: %s %s/%s", srv.authUsed, srv.authUser, srv.authPass)
		}
	})

	t.Run("auth_535_returns_auth_error_and_454_is_retryable", func(t *testing.T) {
		_, clientTLS535, addr535 := startMockSMTPServer(t, true, false, "PLAIN", 535)
		d535 := drivers.NewSMTPDriver(5 * time.Second)
		d535.TLSConfig = clientTLS535
		d535.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, addr535)
		}

		err := d535.Send(context.Background(), map[string]any{
			"host":       "smtp.example.test",
			"encryption": "tls",
			"username":   "u",
			"password":   "bad",
			"from":       "from@example.com",
			"to":         "to@example.com",
		}, messenger.Message{Content: "hi"})
		if err == nil || !messenger.IsAuthError(err) || !messenger.IsPermanentError(err) {
			t.Fatalf("expected AuthError + PermanentError on 535, got %v", err)
		}

		_, clientTLS454, addr454 := startMockSMTPServer(t, true, false, "PLAIN", 454)
		d454 := drivers.NewSMTPDriver(5 * time.Second)
		d454.TLSConfig = clientTLS454
		d454.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, addr454)
		}

		err = d454.Send(context.Background(), map[string]any{
			"host":       "smtp.example.test",
			"encryption": "tls",
			"username":   "u",
			"password":   "temp",
			"from":       "from@example.com",
			"to":         "to@example.com",
		}, messenger.Message{Content: "hi"})
		if err == nil || messenger.IsAuthError(err) || messenger.IsPermanentError(err) {
			t.Fatalf("expected retryable non-auth error on 454, got %v", err)
		}
	})
}
