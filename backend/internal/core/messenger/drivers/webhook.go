package drivers

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"

	"yukideck/internal/core/messenger"
)

const (
	defaultWebhookMethod      = http.MethodPost
	defaultWebhookContentType = "application/json"
	maxWebhookRedirects       = 5
	maxWebhookURLLen          = 4096
	maxWebhookRenderedURLLen  = 8192
	maxWebhookBodyTemplateLen = 32 << 10 // 32 KiB
	maxWebhookRenderedBodyLen = 256 << 10 // 256 KiB
	maxWebhookPlaceholders    = 32
)

// WebhookDriver implements an outbound-only generic HTTPS Webhook channel.
// It enforces HTTPS-only targets (including redirect hops) and validates resolved
// IPs at the dialer layer to prevent SSRF and DNS Rebinding attacks.
type WebhookDriver struct {
	HTTPClient *http.Client
}

func NewWebhookDriver(timeout time.Duration) *WebhookDriver {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	transport := &http.Transport{
		DialContext:         SafeDialer(timeout).DialContext,
		ForceAttemptHTTP2:   true,
		MaxIdleConns:        16,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: timeout,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}
	return &WebhookDriver{
		HTTPClient: &http.Client{
			Timeout:       timeout,
			Transport:     transport,
			CheckRedirect: webhookCheckRedirect,
		},
	}
}

func webhookCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= maxWebhookRedirects {
		return messenger.NewPermanentError(errors.New("Webhook 重定向次数过多"))
	}
	if !strings.EqualFold(req.URL.Scheme, "https") {
		return messenger.NewPermanentError(errors.New("Webhook 重定向目标仅允许使用 https:// 协议"))
	}
	return nil
}

func (d *WebhookDriver) Info() messenger.DriverInfo {
	return messenger.DriverInfo{
		Type:         "webhook",
		DisplayName:  "HTTP Webhook",
		Description:  "通用 HTTPS 推送渠道，支持自定义请求头与模板占位符（{{title}}、{{content}}、{{text}}），可对接 Bark、ntfy、飞书/钉钉/Discord/Slack 等外部服务",
		Capabilities: []messenger.Capability{messenger.CapOutbound},
		Fields: []messenger.ConfigField{
			{
				Key:         "url",
				Label:       "目标 URL",
				Placeholder: "https://example.com/hook（支持 {{title}}、{{content}}、{{text}}）",
				Required:    true,
				Type:        "text",
				FullWidth:   true,
				Help:        "仅支持公网 https:// 地址；URL 中的占位符会自动进行 URL 编码",
			},
			{
				Key:      "method",
				Label:    "请求方法",
				Required: true,
				Type:     "select",
				Default:  defaultWebhookMethod,
				Options: []messenger.ConfigFieldOption{
					{Value: http.MethodPost, Label: "POST"},
					{Value: http.MethodPut, Label: "PUT"},
					{Value: http.MethodGet, Label: "GET"},
				},
			},
			{
				Key:         "content_type",
				Label:       "Content-Type",
				Placeholder: defaultWebhookContentType,
				Required:    false,
				Type:        "text",
				Default:     defaultWebhookContentType,
				Help:        "仅 POST / PUT 生效；JSON 类型会自动转义模板变量中的引号与换行",
			},
			{
				Key:         "headers",
				Label:       "自定义请求头（可选）",
				Placeholder: "每行一条，格式为 Key: Value\nAuthorization: Bearer your-token",
				Secret:      true,
				Required:    false,
				Type:        "textarea",
				FullWidth:   true,
				Help:        "按敏感信息加密存储，留空表示不修改已有请求头",
			},
			{
				Key:         "body_template",
				Label:       "请求体模板（可选）",
				Placeholder: `{"title":"{{title}}","content":"{{content}}"}`,
				Required:    false,
				Type:        "textarea",
				FullWidth:   true,
				Help:        "留空时按 Content-Type 自动构造默认请求体；支持 {{title}}、{{content}}、{{text}}（标题+正文）",
			},
		},
	}
}

func (d *WebhookDriver) ValidateAndMergeConfig(existingPlain, incoming map[string]any) (map[string]any, error) {
	rawURL := getString(incoming, "url")
	if rawURL == "" && existingPlain != nil {
		rawURL = getString(existingPlain, "url")
	}
	if rawURL == "" {
		return nil, errors.New("请填写 Webhook 目标 URL")
	}
	if err := validateWebhookURL(rawURL); err != nil {
		return nil, err
	}

	method := strings.ToUpper(getString(incoming, "method"))
	if method == "" {
		method = defaultWebhookMethod
	}
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodGet:
	default:
		return nil, errors.New("请求方法仅支持 POST、PUT 或 GET")
	}

	contentType := getString(incoming, "content_type")
	if contentType == "" {
		contentType = defaultWebhookContentType
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return nil, errors.New("Content-Type 格式无效")
	}

	var headers string
	if getBool(incoming, "clear_headers") {
		headers = ""
	} else {
		headers = getString(incoming, "headers")
		if headers == "" && existingPlain != nil {
			headers = getString(existingPlain, "headers")
		}
	}
	if headers != "" {
		normalizedHeaders, err := normalizeHeadersText(headers)
		if err != nil {
			return nil, err
		}
		headers = normalizedHeaders
	}

	bodyTemplate := getString(incoming, "body_template")
	if len(bodyTemplate) > maxWebhookBodyTemplateLen {
		return nil, fmt.Errorf("请求体模板长度不能超过 %d KB", maxWebhookBodyTemplateLen/1024)
	}
	if countTemplatePlaceholders(bodyTemplate) > maxWebhookPlaceholders {
		return nil, fmt.Errorf("请求体模板中占位符数量不能超过 %d 个", maxWebhookPlaceholders)
	}
	if bodyTemplate != "" && method != http.MethodGet && isJSONMediaType(mediaType) {
		sample := renderTemplate(bodyTemplate, messenger.Message{
			Title:   "sample title",
			Content: "sample \"quoted\"\ncontent",
		}, escapeJSONStringInner)
		if !json.Valid([]byte(sample)) {
			return nil, errors.New("JSON 请求体模板格式无效，请检查括号与引号（支持 {{title}}、{{content}}、{{text}}）")
		}
	}

	return map[string]any{
		"url":           rawURL,
		"method":        method,
		"content_type":  contentType,
		"headers":       headers,
		"body_template": bodyTemplate,
	}, nil
}

func (d *WebhookDriver) MaskConfig(plain map[string]any) map[string]any {
	headers := getString(plain, "headers")
	return map[string]any{
		"url":            getString(plain, "url"),
		"method":         fallbackString(getString(plain, "method"), defaultWebhookMethod),
		"content_type":   fallbackString(getString(plain, "content_type"), defaultWebhookContentType),
		"body_template":  getString(plain, "body_template"),
		"has_headers":    headers != "",
		"headers_masked": maskHeadersText(headers),
	}
}

func (d *WebhookDriver) Send(ctx context.Context, cfg map[string]any, msg messenger.Message) error {
	rawURL := getString(cfg, "url")
	if rawURL == "" {
		return messenger.NewPermanentError(errors.New("webhook 配置不完整：缺少目标 URL"))
	}
	method := strings.ToUpper(fallbackString(getString(cfg, "method"), defaultWebhookMethod))
	contentType := fallbackString(getString(cfg, "content_type"), defaultWebhookContentType)
	headersText := getString(cfg, "headers")
	bodyTemplate := getString(cfg, "body_template")

	title := strings.TrimSpace(msg.Title)
	content := strings.TrimSpace(msg.Content)
	if title == "" && content == "" {
		return messenger.NewPermanentError(errors.New("消息内容不能为空"))
	}
	cleanMsg := messenger.Message{Title: title, Content: content}

	finalURL, err := buildWebhookURL(rawURL, method, cleanMsg)
	if err != nil {
		return messenger.NewPermanentError(err)
	}

	var bodyReader io.Reader
	if method != http.MethodGet {
		bodyBytes, err := buildWebhookBody(contentType, bodyTemplate, cleanMsg)
		if err != nil {
			return messenger.NewPermanentError(err)
		}
		bodyReader = bytes.NewReader(bodyBytes)
	}

	req, err := http.NewRequestWithContext(ctx, method, finalURL, bodyReader)
	if err != nil {
		return messenger.NewPermanentError(fmt.Errorf("构造 Webhook 请求失败: %w", err))
	}

	parsedHeaders, err := parseHeaderLines(headersText)
	if err != nil {
		return messenger.NewPermanentError(err)
	}
	hasCustomContentType := false
	hasCustomUserAgent := false
	for _, kv := range parsedHeaders {
		req.Header.Add(kv[0], kv[1])
		if strings.EqualFold(kv[0], "Content-Type") {
			hasCustomContentType = true
		}
		if strings.EqualFold(kv[0], "User-Agent") {
			hasCustomUserAgent = true
		}
	}
	if method != http.MethodGet && !hasCustomContentType {
		req.Header.Set("Content-Type", contentType)
	}
	if !hasCustomUserAgent {
		req.Header.Set("User-Agent", "YukiDeck-Webhook/1.0")
	}

	client := d.HTTPClient
	if client == nil {
		client = NewWebhookDriver(10 * time.Second).HTTPClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	// Guardrail: cap response read to 4KB for error diagnostics.
	respSnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}

	snippet := strings.TrimSpace(string(respSnippet))
	if len(snippet) > 200 {
		snippet = snippet[:200] + "..."
	}
	var statusErr error
	if snippet != "" {
		statusErr = fmt.Errorf("webhook 响应 HTTP %d: %s", resp.StatusCode, snippet)
	} else {
		statusErr = fmt.Errorf("webhook 响应 HTTP %d", resp.StatusCode)
	}

	isPermanentHTTP := resp.StatusCode >= 400 && resp.StatusCode < 500 &&
		resp.StatusCode != http.StatusTooManyRequests &&
		resp.StatusCode != http.StatusRequestTimeout
	if isPermanentHTTP {
		return messenger.NewPermanentError(statusErr)
	}
	return statusErr
}

func (d *WebhookDriver) SetupInbound(_ context.Context, _ map[string]any, _, _ string) error {
	return messenger.ErrCapabilityUnsupported
}

func (d *WebhookDriver) TeardownInbound(_ context.Context, _ map[string]any) error {
	return nil
}

func (d *WebhookDriver) ParseInbound(_ context.Context, _ *http.Request, _ map[string]any, _ string) (*messenger.IncomingEvent, error) {
	return nil, messenger.ErrCapabilityUnsupported
}

// --- Webhook Helpers ---

func validateWebhookURL(raw string) error {
	if len(raw) > maxWebhookURLLen {
		return fmt.Errorf("目标 URL 长度不能超过 %d 字节", maxWebhookURLLen)
	}
	if countTemplatePlaceholders(raw) > maxWebhookPlaceholders {
		return fmt.Errorf("目标 URL 中占位符数量不能超过 %d 个", maxWebhookPlaceholders)
	}
	if strings.ContainsAny(raw, "\r\n ") {
		return errors.New("目标 URL 不能包含空格或换行符")
	}
	sample := renderTemplate(raw, messenger.Message{Title: "title", Content: "content"}, url.PathEscape)
	u, err := url.Parse(sample)
	if err != nil {
		return fmt.Errorf("目标 URL 格式无效: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return errors.New("目标 URL 仅支持 https:// 协议")
	}
	if u.Host == "" {
		return errors.New("目标 URL 缺少主机地址")
	}
	return nil
}

func countTemplatePlaceholders(s string) int {
	return strings.Count(s, "{{title}}") +
		strings.Count(s, "{{content}}") +
		strings.Count(s, "{{text}}")
}

func hasTemplatePlaceholder(s string) bool {
	return countTemplatePlaceholders(s) > 0
}

func buildWebhookURL(rawURL, method string, msg messenger.Message) (string, error) {
	if len(rawURL) > maxWebhookURLLen {
		return "", fmt.Errorf("目标 URL 长度超出安全上限 (%d 字节)", maxWebhookURLLen)
	}
	var finalURL string
	if hasTemplatePlaceholder(rawURL) {
		if countTemplatePlaceholders(rawURL) > maxWebhookPlaceholders {
			return "", fmt.Errorf("目标 URL 占位符数量超出上限 (%d)", maxWebhookPlaceholders)
		}
		beforeFrag, frag, hasFrag := strings.Cut(rawURL, "#")
		basePart, queryPart, hasQuery := strings.Cut(beforeFrag, "?")
		renderedBase, err := renderTemplateBounded(basePart, msg, url.PathEscape, maxWebhookRenderedURLLen)
		if err != nil {
			return "", err
		}
		var sb strings.Builder
		sb.WriteString(renderedBase)
		if hasQuery {
			renderedQuery, err := renderTemplateBounded(queryPart, msg, url.QueryEscape, maxWebhookRenderedURLLen)
			if err != nil {
				return "", err
			}
			sb.WriteByte('?')
			sb.WriteString(renderedQuery)
		}
		if hasFrag {
			renderedFrag, err := renderTemplateBounded(frag, msg, url.QueryEscape, maxWebhookRenderedURLLen)
			if err != nil {
				return "", err
			}
			sb.WriteByte('#')
			sb.WriteString(renderedFrag)
		}
		finalURL = sb.String()
		if len(finalURL) > maxWebhookRenderedURLLen {
			return "", fmt.Errorf("渲染后的目标 URL 长度超出安全上限 (%d 字节)", maxWebhookRenderedURLLen)
		}
		u, err := url.Parse(finalURL)
		if err != nil || u.Host == "" {
			return "", errors.New("渲染后的目标 URL 无效")
		}
		if !strings.EqualFold(u.Scheme, "https") {
			return "", errors.New("目标 URL 仅支持 https:// 协议")
		}
		return finalURL, nil
	}

	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "", errors.New("目标 URL 格式无效")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", errors.New("目标 URL 仅支持 https:// 协议")
	}
	if method == http.MethodGet {
		q := u.Query()
		if msg.Title != "" {
			q.Set("title", msg.Title)
		}
		if msg.Content != "" {
			q.Set("content", msg.Content)
		}
		u.RawQuery = q.Encode()
	}
	finalURL = u.String()
	if len(finalURL) > maxWebhookRenderedURLLen {
		return "", fmt.Errorf("渲染后的目标 URL 长度超出安全上限 (%d 字节)", maxWebhookRenderedURLLen)
	}
	return finalURL, nil
}

func buildWebhookBody(contentType, bodyTemplate string, msg messenger.Message) ([]byte, error) {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = defaultWebhookContentType
	}
	mediaType = strings.ToLower(mediaType)

	if bodyTemplate != "" {
		if len(bodyTemplate) > maxWebhookBodyTemplateLen {
			return nil, fmt.Errorf("请求体模板长度超出安全上限 (%d KB)", maxWebhookBodyTemplateLen/1024)
		}
		if countTemplatePlaceholders(bodyTemplate) > maxWebhookPlaceholders {
			return nil, fmt.Errorf("请求体模板占位符数量超出上限 (%d)", maxWebhookPlaceholders)
		}
		var escapeFn func(string) string
		switch {
		case isJSONMediaType(mediaType):
			escapeFn = escapeJSONStringInner
		case mediaType == "application/x-www-form-urlencoded":
			escapeFn = url.QueryEscape
		default:
			escapeFn = func(s string) string { return s }
		}
		rendered, err := renderTemplateBounded(bodyTemplate, msg, escapeFn, maxWebhookRenderedBodyLen)
		if err != nil {
			return nil, err
		}
		return []byte(rendered), nil
	}

	var out []byte
	switch {
	case isJSONMediaType(mediaType):
		out, err = json.Marshal(struct {
			Title   string `json:"title"`
			Content string `json:"content"`
		}{
			Title:   msg.Title,
			Content: msg.Content,
		})
		if err != nil {
			return nil, err
		}
	case mediaType == "application/x-www-form-urlencoded":
		vals := url.Values{}
		if msg.Title != "" {
			vals.Set("title", msg.Title)
		}
		if msg.Content != "" {
			vals.Set("content", msg.Content)
		}
		out = []byte(vals.Encode())
	default:
		out = []byte(combineMessageText(msg))
	}
	if len(out) > maxWebhookRenderedBodyLen {
		return nil, fmt.Errorf("渲染后的请求体大小超出安全上限 (%d KB)", maxWebhookRenderedBodyLen/1024)
	}
	return out, nil
}

func renderTemplateBounded(tmpl string, msg messenger.Message, escape func(string) string, maxOutBytes int) (string, error) {
	combined := combineMessageText(msg)
	titleEsc := escape(msg.Title)
	contentEsc := escape(msg.Content)
	textEsc := escape(combined)

	// Predict exact expanded byte size before allocating to prevent multiplicative OOM.
	cTitle := strings.Count(tmpl, "{{title}}")
	cContent := strings.Count(tmpl, "{{content}}")
	cText := strings.Count(tmpl, "{{text}}")
	estLen := int64(len(tmpl)) +
		int64(cTitle)*int64(len(titleEsc)-len("{{title}}")) +
		int64(cContent)*int64(len(contentEsc)-len("{{content}}")) +
		int64(cText)*int64(len(textEsc)-len("{{text}}"))
	if estLen > int64(maxOutBytes) {
		return "", fmt.Errorf("模板渲染结果超出服务器安全大小上限 (%d KB)", maxOutBytes/1024)
	}
	r := strings.NewReplacer(
		"{{title}}", titleEsc,
		"{{content}}", contentEsc,
		"{{text}}", textEsc,
	)
	return r.Replace(tmpl), nil
}

func renderTemplate(tmpl string, msg messenger.Message, escape func(string) string) string {
	combined := combineMessageText(msg)
	r := strings.NewReplacer(
		"{{title}}", escape(msg.Title),
		"{{content}}", escape(msg.Content),
		"{{text}}", escape(combined),
	)
	return r.Replace(tmpl)
}

func escapeJSONStringInner(s string) string {
	b, err := json.Marshal(s)
	if err != nil || len(b) < 2 {
		return ""
	}
	return string(b[1 : len(b)-1])
}

func isJSONMediaType(mediaType string) bool {
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	return mt == "application/json" || strings.HasSuffix(mt, "+json")
}

func combineMessageText(msg messenger.Message) string {
	title := strings.TrimSpace(msg.Title)
	content := strings.TrimSpace(msg.Content)
	switch {
	case title != "" && content != "":
		return title + "\n\n" + content
	case title != "":
		return title
	default:
		return content
	}
}

func parseHeaderLines(raw string) ([][2]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	out := make([][2]string, 0, len(lines))
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		key, val, ok := strings.Cut(trimmed, ":")
		if !ok {
			return nil, fmt.Errorf("自定义请求头第 %d 行格式无效，需使用 Key: Value 格式", i+1)
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if key == "" || !isValidHeaderName(key) {
			return nil, fmt.Errorf("自定义请求头第 %d 行名称无效: %q", i+1, key)
		}
		if strings.ContainsAny(val, "\r\n") {
			return nil, fmt.Errorf("自定义请求头第 %d 行包含非法换行符", i+1)
		}
		if strings.EqualFold(key, "Host") {
			return nil, errors.New("自定义请求头不允许覆盖 Host")
		}
		out = append(out, [2]string{key, val})
	}
	return out, nil
}

func normalizeHeadersText(raw string) (string, error) {
	pairs, err := parseHeaderLines(raw)
	if err != nil {
		return "", err
	}
	lines := make([]string, 0, len(pairs))
	for _, kv := range pairs {
		lines = append(lines, kv[0]+": "+kv[1])
	}
	return strings.Join(lines, "\n"), nil
}

func maskHeadersText(raw string) string {
	pairs, err := parseHeaderLines(raw)
	if err != nil || len(pairs) == 0 {
		return ""
	}
	lines := make([]string, 0, len(pairs))
	for _, kv := range pairs {
		lines = append(lines, kv[0]+": ****")
	}
	return strings.Join(lines, "\n")
}

func isValidHeaderName(name string) bool {
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c <= 0x20 || c >= 0x7f {
			return false
		}
		if strings.ContainsRune("()<>@,;:\\\"/[]?={}", rune(c)) {
			return false
		}
	}
	return len(name) > 0
}

func fallbackString(val, def string) string {
	if strings.TrimSpace(val) == "" {
		return def
	}
	return val
}

func getBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return false
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(strings.TrimSpace(t), "true")
	default:
		return false
	}
}
