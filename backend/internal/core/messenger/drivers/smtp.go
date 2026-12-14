package drivers

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"yukideck/internal/core/crypto"
	"yukideck/internal/core/messenger"
)

const (
	smtpEncryptionTLS      = "tls"
	smtpEncryptionSTARTTLS = "starttls"
	smtpEncryptionNone     = "none"
	defaultSMTPPort        = "465"
)

// SMTPDriver implements an outbound-only email notification channel using a user's own SMTP server.
type SMTPDriver struct {
	Timeout   time.Duration
	TLSConfig *tls.Config // Optional override for testing with custom CAs
}

func NewSMTPDriver(timeout time.Duration) *SMTPDriver {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &SMTPDriver{Timeout: timeout}
}

func (d *SMTPDriver) Info() messenger.DriverInfo {
	return messenger.DriverInfo{
		Type:         "smtp",
		DisplayName:  "SMTP 邮件",
		Description:  "通过个人 SMTP 服务器发送邮件通知（支持 SSL/TLS、STARTTLS 与多收件人）",
		Capabilities: []messenger.Capability{messenger.CapOutbound},
		Fields: []messenger.ConfigField{
			{
				Key:         "host",
				Label:       "SMTP 服务器",
				Placeholder: "例如：smtp.qq.com、smtp.gmail.com",
				Required:    true,
				Type:        "text",
			},
			{
				Key:         "port",
				Label:       "端口",
				Placeholder: "465（SSL/TLS）或 587（STARTTLS）",
				Required:    true,
				Type:        "text",
				Default:     defaultSMTPPort,
			},
			{
				Key:      "encryption",
				Label:    "加密方式",
				Required: true,
				Type:     "select",
				Default:  smtpEncryptionTLS,
				Options: []messenger.ConfigFieldOption{
					{Value: smtpEncryptionTLS, Label: "SSL / TLS（隐式加密，常用 465）"},
					{Value: smtpEncryptionSTARTTLS, Label: "STARTTLS（升级加密，常用 587）"},
					{Value: smtpEncryptionNone, Label: "无加密（仅限内网中继，常用 25）"},
				},
			},
			{
				Key:         "username",
				Label:       "用户名（可选）",
				Placeholder: "邮箱账号，无认证中继可留空",
				Required:    false,
				Type:        "text",
			},
			{
				Key:         "password",
				Label:       "密码 / 授权码（可选）",
				Placeholder: "SMTP 登录密码或邮箱授权码",
				Secret:      true,
				Required:    false,
				Type:        "password",
			},
			{
				Key:         "subject_prefix",
				Label:       "主题前缀（可选）",
				Placeholder: "例如：[YukiDeck]",
				Required:    false,
				Type:        "text",
			},
			{
				Key:         "from",
				Label:       "发件人（From）",
				Placeholder: "you@example.com 或 YukiDeck <you@example.com>",
				Required:    true,
				Type:        "text",
			},
			{
				Key:         "to",
				Label:       "收件人（To）",
				Placeholder: "多个收件人用英文逗号分隔",
				Required:    true,
				Type:        "text",
			},
		},
	}
}

func (d *SMTPDriver) ValidateAndMergeConfig(existingPlain, incoming map[string]any) (map[string]any, error) {
	host := getString(incoming, "host")
	if host == "" && existingPlain != nil {
		host = getString(existingPlain, "host")
	}
	if host == "" {
		return nil, errors.New("请填写 SMTP 服务器地址")
	}
	if strings.ContainsAny(host, " \t\r\n/:") {
		return nil, errors.New("SMTP 服务器地址格式无效（请仅填写主机名或 IP，不要包含端口或协议）")
	}

	portStr := getString(incoming, "port")
	if portStr == "" {
		portStr = defaultSMTPPort
	}
	portNum, err := strconv.Atoi(portStr)
	if err != nil || portNum < 1 || portNum > 65535 {
		return nil, errors.New("SMTP 端口必须为 1~65535 的整数")
	}

	encryption := strings.ToLower(getString(incoming, "encryption"))
	if encryption == "" {
		encryption = smtpEncryptionTLS
	}
	switch encryption {
	case smtpEncryptionTLS, smtpEncryptionSTARTTLS, smtpEncryptionNone:
	default:
		return nil, errors.New("加密方式仅支持 tls、starttls 或 none")
	}

	username := getString(incoming, "username")
	if strings.ContainsAny(username, "\r\n") {
		return nil, errors.New("SMTP 用户名不能包含换行符")
	}

	var password string
	if getBool(incoming, "clear_password") {
		password = ""
	} else {
		password = getString(incoming, "password")
		if password == "" && existingPlain != nil {
			password = getString(existingPlain, "password")
		}
	}
	if strings.ContainsAny(password, "\r\n") {
		return nil, errors.New("SMTP 密码不能包含换行符")
	}

	fromRaw := getString(incoming, "from")
	if fromRaw == "" && existingPlain != nil {
		fromRaw = getString(existingPlain, "from")
	}
	if fromRaw == "" {
		return nil, errors.New("请填写发件人邮箱（From）")
	}
	if strings.ContainsAny(fromRaw, "\r\n") {
		return nil, errors.New("发件人格式不能包含换行符")
	}
	if _, err := mail.ParseAddress(fromRaw); err != nil {
		return nil, fmt.Errorf("发件人邮箱格式无效: %w", err)
	}

	toRaw := strings.ReplaceAll(getString(incoming, "to"), "，", ",")
	if toRaw == "" && existingPlain != nil {
		toRaw = getString(existingPlain, "to")
	}
	if toRaw == "" {
		return nil, errors.New("请填写收件人邮箱（To）")
	}
	if strings.ContainsAny(toRaw, "\r\n") {
		return nil, errors.New("收件人格式不能包含换行符")
	}
	toAddrs, err := mail.ParseAddressList(toRaw)
	if err != nil || len(toAddrs) == 0 {
		return nil, errors.New("收件人邮箱格式无效（多个收件人请用逗号分隔）")
	}

	subjectPrefix := getString(incoming, "subject_prefix")
	if strings.ContainsAny(subjectPrefix, "\r\n") {
		return nil, errors.New("主题前缀不能包含换行符")
	}

	return map[string]any{
		"host":           host,
		"port":           strconv.Itoa(portNum),
		"encryption":     encryption,
		"username":       username,
		"password":       password,
		"from":           fromRaw,
		"to":             toRaw,
		"subject_prefix": subjectPrefix,
	}, nil
}

func (d *SMTPDriver) MaskConfig(plain map[string]any) map[string]any {
	password := getString(plain, "password")
	return map[string]any{
		"host":            getString(plain, "host"),
		"port":            fallbackString(getString(plain, "port"), defaultSMTPPort),
		"encryption":      fallbackString(getString(plain, "encryption"), smtpEncryptionTLS),
		"username":        getString(plain, "username"),
		"password_masked": crypto.MaskSecret(password),
		"has_password":    password != "",
		"from":            getString(plain, "from"),
		"to":              getString(plain, "to"),
		"subject_prefix":  getString(plain, "subject_prefix"),
	}
}

func (d *SMTPDriver) Send(ctx context.Context, cfg map[string]any, msg messenger.Message) error {
	host := getString(cfg, "host")
	port := fallbackString(getString(cfg, "port"), defaultSMTPPort)
	encryption := strings.ToLower(fallbackString(getString(cfg, "encryption"), smtpEncryptionTLS))
	username := getString(cfg, "username")
	password := getString(cfg, "password")
	fromRaw := getString(cfg, "from")
	toRaw := strings.ReplaceAll(getString(cfg, "to"), "，", ",")
	subjectPrefix := getString(cfg, "subject_prefix")

	if host == "" || fromRaw == "" || toRaw == "" {
		return messenger.NewPermanentError(errors.New("smtp 配置不完整"))
	}

	title := strings.TrimSpace(msg.Title)
	content := strings.TrimSpace(msg.Content)
	if title == "" && content == "" {
		return messenger.NewPermanentError(errors.New("消息内容不能为空"))
	}

	fromAddr, err := mail.ParseAddress(fromRaw)
	if err != nil {
		return messenger.NewPermanentError(fmt.Errorf("发件人地址无效: %w", err))
	}
	toAddrs, err := mail.ParseAddressList(toRaw)
	if err != nil || len(toAddrs) == 0 {
		return messenger.NewPermanentError(errors.New("收件人地址无效"))
	}

	timeout := d.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}

	addr := net.JoinHostPort(host, port)
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("连接 SMTP 服务器失败: %w", err)
	}
	_ = conn.SetDeadline(deadline)

	tlsCfg := d.buildTLSConfig(host)
	if encryption == smtpEncryptionTLS {
		tlsConn := tls.Client(conn, tlsCfg)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return classifySMTPError(fmt.Errorf("SMTP TLS 握手失败: %w", err))
		}
		conn = tlsConn
	}

	client, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return classifySMTPError(fmt.Errorf("初始化 SMTP 客户端失败: %w", err))
	}
	closed := false
	defer func() {
		if !closed {
			_ = client.Close()
		}
	}()

	if encryption == smtpEncryptionSTARTTLS {
		ok, _ := client.Extension("STARTTLS")
		if !ok {
			return messenger.NewPermanentError(errors.New("SMTP 服务器不支持 STARTTLS"))
		}
		if err := client.StartTLS(tlsCfg); err != nil {
			return classifySMTPError(fmt.Errorf("SMTP STARTTLS 升级失败: %w", err))
		}
	}

	if username != "" || password != "" {
		auth := selectSMTPAuth(client, username, password, host, encryption == smtpEncryptionNone)
		if err := client.Auth(auth); err != nil {
			return classifySMTPError(fmt.Errorf("SMTP 认证失败: %w", err))
		}
	}

	if err := client.Mail(fromAddr.Address); err != nil {
		return classifySMTPError(fmt.Errorf("SMTP MAIL FROM 失败: %w", err))
	}
	for _, rcpt := range toAddrs {
		if err := client.Rcpt(rcpt.Address); err != nil {
			return classifySMTPError(fmt.Errorf("SMTP RCPT TO (%s) 失败: %w", rcpt.Address, err))
		}
	}

	wc, err := client.Data()
	if err != nil {
		return classifySMTPError(fmt.Errorf("SMTP DATA 失败: %w", err))
	}
	rawEmail, err := buildRFC5322Message(host, fromAddr, toAddrs, subjectPrefix, title, content)
	if err != nil {
		_ = wc.Close()
		return messenger.NewPermanentError(err)
	}
	if _, err := wc.Write(rawEmail); err != nil {
		_ = wc.Close()
		return classifySMTPError(fmt.Errorf("写入邮件正文失败: %w", err))
	}
	if err := wc.Close(); err != nil {
		return classifySMTPError(fmt.Errorf("提交邮件失败: %w", err))
	}

	if err := client.Quit(); err != nil {
		// Mail is already accepted after DATA close; ignore benign post-DATA quit errors.
		_ = client.Close()
	}
	closed = true
	return nil
}

func (d *SMTPDriver) SetupInbound(_ context.Context, _ map[string]any, _, _ string) error {
	return messenger.ErrCapabilityUnsupported
}

func (d *SMTPDriver) TeardownInbound(_ context.Context, _ map[string]any) error {
	return nil
}

func (d *SMTPDriver) ParseInbound(_ context.Context, _ *http.Request, _ map[string]any, _ string) (*messenger.IncomingEvent, error) {
	return nil, messenger.ErrCapabilityUnsupported
}

func (d *SMTPDriver) buildTLSConfig(host string) *tls.Config {
	if d.TLSConfig != nil {
		cp := d.TLSConfig.Clone()
		if cp.ServerName == "" {
			cp.ServerName = host
		}
		return cp
	}
	return &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
	}
}

// --- SMTP Auth & Message Helpers ---

func selectSMTPAuth(client *smtp.Client, username, password, host string, allowUnencrypted bool) smtp.Auth {
	ok, mechs := client.Extension("AUTH")
	if ok {
		upper := strings.ToUpper(mechs)
		if !strings.Contains(upper, "PLAIN") && strings.Contains(upper, "LOGIN") {
			return &smtpLoginAuth{username: username, password: password}
		}
	}
	if allowUnencrypted {
		return &smtpPlainUnencryptedAuth{username: username, password: password}
	}
	return smtp.PlainAuth("", username, password, host)
}

type smtpPlainUnencryptedAuth struct {
	username string
	password string
}

func (a *smtpPlainUnencryptedAuth) Start(_ *smtp.ServerInfo) (string, []byte, error) {
	resp := []byte("\x00" + a.username + "\x00" + a.password)
	return "PLAIN", resp, nil
}

func (a *smtpPlainUnencryptedAuth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return nil, errors.New("unexpected SMTP PLAIN challenge")
	}
	return nil, nil
}

type smtpLoginAuth struct {
	username string
	password string
}

func (a *smtpLoginAuth) Start(_ *smtp.ServerInfo) (string, []byte, error) {
	return "LOGIN", nil, nil
}

func (a *smtpLoginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	prompt := strings.ToLower(strings.TrimSpace(string(fromServer)))
	switch {
	case strings.Contains(prompt, "user"):
		return []byte(a.username), nil
	case strings.Contains(prompt, "pass"):
		return []byte(a.password), nil
	default:
		return nil, fmt.Errorf("unexpected SMTP LOGIN prompt: %q", string(fromServer))
	}
}

func buildRFC5322Message(host string, from *mail.Address, to []*mail.Address, subjectPrefix, title, content string) ([]byte, error) {
	subject := sanitizeHeaderValue(title)
	if subject == "" {
		subject = deriveSubjectFromContent(content)
	}
	if prefix := sanitizeHeaderValue(subjectPrefix); prefix != "" {
		subject = prefix + " " + subject
	}

	bodyText := content
	if bodyText == "" {
		bodyText = title
	}
	// Normalize line endings to CRLF per RFC 5322.
	bodyText = strings.ReplaceAll(bodyText, "\r\n", "\n")
	bodyText = strings.ReplaceAll(bodyText, "\r", "\n")
	bodyText = strings.ReplaceAll(bodyText, "\n", "\r\n")

	toFormatted := make([]string, 0, len(to))
	for _, a := range to {
		toFormatted = append(toFormatted, a.String())
	}

	var buf bytes.Buffer
	buf.WriteString("From: " + from.String() + "\r\n")
	buf.WriteString("To: " + strings.Join(toFormatted, ", ") + "\r\n")
	buf.WriteString("Subject: " + mime.BEncoding.Encode("utf-8", subject) + "\r\n")
	buf.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
	buf.WriteString("Message-ID: " + generateMessageID(host) + "\r\n")
	buf.WriteString("MIME-Version: 1.0\r\n")
	buf.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	buf.WriteString("Content-Transfer-Encoding: quoted-printable\r\n")
	buf.WriteString("\r\n")

	qpw := quotedprintable.NewWriter(&buf)
	if _, err := qpw.Write([]byte(bodyText)); err != nil {
		return nil, err
	}
	if err := qpw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func sanitizeHeaderValue(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func deriveSubjectFromContent(content string) string {
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		runes := []rune(trimmed)
		if len(runes) > 60 {
			return string(runes[:60]) + "..."
		}
		return trimmed
	}
	return "YukiDeck 通知"
}

func generateMessageID(host string) string {
	var randBytes [8]byte
	_, _ = rand.Read(randBytes[:])
	domain := strings.TrimSpace(host)
	if domain == "" || net.ParseIP(domain) != nil {
		domain = "yukideck.local"
	}
	return fmt.Sprintf("<%d.%s@%s>", time.Now().UnixNano(), hex.EncodeToString(randBytes[:]), domain)
}

func classifySMTPError(err error) error {
	if err == nil {
		return nil
	}
	var protoErr *textproto.Error
	if errors.As(err, &protoErr) && protoErr.Code >= 500 && protoErr.Code < 600 {
		return messenger.NewPermanentError(err)
	}
	var unknownAuthErr x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	var certInvalidErr x509.CertificateInvalidError
	if errors.As(err, &unknownAuthErr) || errors.As(err, &hostnameErr) || errors.As(err, &certInvalidErr) {
		return messenger.NewPermanentError(err)
	}
	return err
}
