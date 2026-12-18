package mijia

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"yukideck/internal/core/httpx"
)

const (
	mijiaMaxSpecCacheEntries = 512
	mijiaMaxIconCacheEntries = 512
)

const (
	passportBaseURL   = "https://account.xiaomi.com"
	miotSpecBaseURL   = "https://miot-spec.org"
	miotSpecHomeBase  = "https://home.miot-spec.com"
	mihomeAppVersion  = "10.6.204"
	maxCloudRespBytes = 10 << 20 // 10 MiB guardrail
	maxIconBytes      = 2 << 20  // 2 MiB guardrail
)

var (
	ErrUnauthorized   = errors.New("mijia cloud unauthorized")
	ErrSessionExpired = errors.New("mijia passToken expired")
	ErrRateLimited    = errors.New("mijia cloud rate limited")
)

type CloudRateLimitError struct {
	RetryAfter time.Duration
	Code       int
	Message    string
	URI        string
}

func (e *CloudRateLimitError) Error() string {
	var details []string
	if e.Code != 0 || e.Message != "" {
		if e.Message != "" {
			details = append(details, fmt.Sprintf("code %d: %s", e.Code, e.Message))
		} else {
			details = append(details, fmt.Sprintf("code %d", e.Code))
		}
	}
	if e.RetryAfter > 0 {
		details = append(details, fmt.Sprintf("retry after %s", e.RetryAfter.Round(time.Second)))
	}
	base := "mijia cloud HTTP 429"
	if e.URI != "" {
		base += " on " + e.URI
	}
	if len(details) > 0 {
		return fmt.Sprintf("%s (%s)", base, strings.Join(details, ", "))
	}
	return base
}

func (e *CloudRateLimitError) Unwrap() error {
	return ErrRateLimited
}

func parseCloudRateLimitError(uri, retryAfterHeader string, body []byte, now time.Time) *CloudRateLimitError {
	rl := &CloudRateLimitError{
		RetryAfter: parseRetryAfter(retryAfterHeader, now),
		URI:        uri,
	}
	var env struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Result  struct {
			WaitSecond int `json:"wait_second"`
		} `json:"result"`
	}
	if len(body) > 0 && json.Unmarshal(body, &env) == nil {
		rl.Code = env.Code
		rl.Message = strings.TrimSpace(env.Message)
		if rl.RetryAfter <= 0 && env.Result.WaitSecond > 0 {
			rl.RetryAfter = time.Duration(env.Result.WaitSecond) * time.Second
		}
	}
	return rl
}

func parseRetryAfter(header string, now time.Time) time.Duration {
	h := strings.TrimSpace(header)
	if h == "" {
		return 0
	}
	if secs, err := strconv.Atoi(h); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(h); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

// StoredCredentials is serialized and encrypted via core/crypto.EncryptJSON under UserScope(userID, "mijia").
type StoredCredentials struct {
	UserID       string `json:"user_id"`
	CUserID      string `json:"c_user_id"`
	PassToken    string `json:"pass_token"`
	Ssecurity    string `json:"ssecurity"`
	ServiceToken string `json:"service_token"`
	DeviceID     string `json:"device_id"`
}

// CloudClient defines strictly read-only Xiaomi Passport & MiHome Cloud operations.
// By design it exposes NO prop/set, action, or scene-execution methods.
type CloudClient interface {
	StartQRLogin(ctx context.Context) (*QRLoginInit, error)
	DownloadQRImage(ctx context.Context, qrURL string) ([]byte, error)
	WaitQRLogin(ctx context.Context, lpURL string, timeout time.Duration) (*PassportLoginResult, error)
	CompleteServiceLogin(ctx context.Context, creds *StoredCredentials, location string, nonce int64) (string, error)
	RenewSession(ctx context.Context, creds StoredCredentials) (StoredCredentials, error)

	GetHomes(ctx context.Context, country string, creds StoredCredentials) ([]CloudHome, error)
	GetDeviceListPage(ctx context.Context, country string, creds StoredCredentials) ([]CloudDevice, error)
	GetConsumables(ctx context.Context, country string, creds StoredCredentials, homeID, ownerID int64) ([]ConsumableItem, error)
	GetMIoTProps(ctx context.Context, country string, creds StoredCredentials, reqs []MIoTPropRequest) ([]MIoTPropResult, error)
	GetUserDeviceData(ctx context.Context, country string, creds StoredCredentials, did, key string, startUnix, endUnix int64, limit int) ([]CloudDataPoint, error)
	GetUserStatistics(ctx context.Context, country string, creds StoredCredentials, did, dataType, key string, startUnix, endUnix int64, limit int) ([]CloudStatPoint, error)
	FetchMIoTSpec(ctx context.Context, specType string) (*MIoTSpecDoc, error)
	FetchProductIconURL(ctx context.Context, model string) (string, error)
	DownloadIcon(ctx context.Context, iconURL string) ([]byte, string, error)
}

type QRLoginInit struct {
	LoginURL string
	QRURL    string
	LPURL    string
	Timeout  int64
}

type PassportLoginResult struct {
	UserID    string
	CUserID   string
	PassToken string
	Ssecurity string
	Location  string
	Nonce     int64
}

type CloudRoom struct {
	ID   string   `json:"id"`
	Name string   `json:"name"`
	DIDs []string `json:"dids"`
}

type CloudHome struct {
	ID       string      `json:"id"`
	UID      int64       `json:"uid"`
	Name     string      `json:"name"`
	DIDs     []string    `json:"dids"`
	RoomList []CloudRoom `json:"roomlist"`
}

type CloudDevice struct {
	DID             string
	Name            string
	Model           string
	SpecType        string
	IsOnline        bool
	RSSI            *int
	FirmwareVersion string
	LocalIP         string
	SSID            string
	IconURL         string
}

type MIoTPropRequest struct {
	DID  string `json:"did"`
	SIID int    `json:"siid"`
	PIID int    `json:"piid"`
}

type MIoTPropResult struct {
	DID   string `json:"did"`
	SIID  int    `json:"siid"`
	PIID  int    `json:"piid"`
	Code  int    `json:"code"`
	Value any    `json:"value"`
}

type CloudDataPoint struct {
	Time   int64
	Values []float64
	Raw    string
}

type CloudStatPoint struct {
	Time   int64
	Values []float64
	Raw    string
}

type MIoTSpecProperty struct {
	SIID        int
	PIID        int
	ServiceType string
	ServiceDesc string
	PropType    string
	PropDesc    string
	Format      string
	Unit        string
	Access      []string
}

type MIoTSpecDoc struct {
	Type       string
	Properties []MIoTSpecProperty
}

// --- Pure Crypto Primitives for Xiaomi Passport & MiHome RC4 v2 ---

func stripJSONPrefix(b []byte) []byte {
	trimmed := strings.TrimSpace(string(b))
	trimmed = strings.TrimPrefix(trimmed, "&&&START&&&")
	return []byte(strings.TrimSpace(trimmed))
}

func computeClientSign(nonce int64, ssecurity string) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("nonce=%d&%s", nonce, ssecurity)))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func computeSignedNonce(ssecurity, nonce string) (string, error) {
	secBytes, err := base64.StdEncoding.DecodeString(ssecurity)
	if err != nil {
		return "", fmt.Errorf("decode ssecurity: %w", err)
	}
	nonceBytes, err := base64.StdEncoding.DecodeString(nonce)
	if err != nil {
		return "", fmt.Errorf("decode nonce: %w", err)
	}
	h := sha256.New()
	h.Write(secBytes)
	h.Write(nonceBytes)
	return base64.StdEncoding.EncodeToString(h.Sum(nil)), nil
}

func makeCloudNonce(now time.Time, r io.Reader) (string, error) {
	buf := make([]byte, 12)
	if _, err := io.ReadFull(r, buf[:8]); err != nil {
		return "", err
	}
	binary.BigEndian.PutUint32(buf[8:], uint32(now.Unix()/60))
	return base64.StdEncoding.EncodeToString(buf), nil
}

func computeEncSignature(uri, method, signedNonce string, params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys)+3)
	parts = append(parts, strings.ToUpper(method), uri)
	for _, k := range keys {
		parts = append(parts, k+"="+params[k])
	}
	parts = append(parts, signedNonce)
	sum := sha1.Sum([]byte(strings.Join(parts, "&")))
	return base64.StdEncoding.EncodeToString(sum[:])
}

type rc4State struct {
	s    [256]byte
	i, j byte
}

func rc4Drop1024(key, input []byte) ([]byte, error) {
	if len(key) == 0 {
		return nil, errors.New("empty rc4 key")
	}
	var st rc4State
	for i := range st.s {
		st.s[i] = byte(i)
	}
	var j byte
	for i := 0; i < 256; i++ {
		j += st.s[i] + key[i%len(key)]
		st.s[i], st.s[j] = st.s[j], st.s[i]
	}
	drop := make([]byte, 1024)
	st.xorKeyStream(drop, drop)
	out := make([]byte, len(input))
	st.xorKeyStream(out, input)
	return out, nil
}

func (st *rc4State) xorKeyStream(dst, src []byte) {
	for k, b := range src {
		st.i++
		st.j += st.s[st.i]
		st.s[st.i], st.s[st.j] = st.s[st.j], st.s[st.i]
		dst[k] = b ^ st.s[st.s[st.i]+st.s[st.j]]
	}
}

func generateDeviceID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "yukideckmijia001"
	}
	return strings.ToUpper(hex.EncodeToString(buf))
}

func cloudBaseURL(country string) string {
	c := strings.ToLower(strings.TrimSpace(country))
	if c == "" || c == "cn" {
		return "https://api.io.mi.com/app"
	}
	return "https://" + c + ".api.io.mi.com/app"
}

// --- HTTP Implementation ---

type cachedSpec struct {
	doc       *MIoTSpecDoc
	fetchedAt time.Time
}

type cachedIconURL struct {
	url       string
	fetchedAt time.Time
}

type HTTPMijiaClient struct {
	httpClient      *http.Client
	timeout         time.Duration
	defaultDeviceID string

	specMu    sync.RWMutex
	specCache map[string]cachedSpec

	iconMu    sync.RWMutex
	iconCache map[string]cachedIconURL
}

func NewHTTPMijiaClient(timeout time.Duration) *HTTPMijiaClient {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if timeout < 15*time.Second {
		timeout = 15 * time.Second
	}
	return &HTTPMijiaClient{
		httpClient:      &http.Client{Timeout: timeout},
		timeout:         timeout,
		defaultDeviceID: generateDeviceID(),
		specCache:       make(map[string]cachedSpec),
		iconCache:       make(map[string]cachedIconURL),
	}
}

func mihomeUserAgentFor(deviceID string) string {
	id := strings.TrimSpace(deviceID)
	if id == "" {
		id = "DEFAULT000000001"
	}
	return fmt.Sprintf("Android-14-%s-Xiaomi-14-136-%s APP/com.xiaomi.mihome APPV/%s", mihomeAppVersion, id, mihomeAppVersion)
}

func (c *HTTPMijiaClient) userAgent(deviceID string) string {
	if strings.TrimSpace(deviceID) != "" {
		return mihomeUserAgentFor(deviceID)
	}
	return mihomeUserAgentFor(c.defaultDeviceID)
}

func (c *HTTPMijiaClient) StartQRLogin(ctx context.Context) (*QRLoginInit, error) {
	u := passportBaseURL + "/longPolling/loginUrl?sid=xiaomiio&_json=true&qrsize=240"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.userAgent(""))
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request qr loginUrl: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCloudRespBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("passport loginUrl HTTP %d", resp.StatusCode)
	}
	m, err := parseRawJSONMap(body)
	if err != nil {
		return nil, fmt.Errorf("parse loginUrl response: %w", err)
	}
	init := &QRLoginInit{
		LoginURL: jsonMapString(m, "loginUrl"),
		QRURL:    jsonMapString(m, "qr"),
		LPURL:    jsonMapString(m, "lp"),
		Timeout:  jsonMapInt64(m, "timeout"),
	}
	if init.Timeout <= 0 {
		init.Timeout = 300
	}
	if init.QRURL == "" || init.LPURL == "" {
		return nil, errors.New("xiaomi passport returned incomplete qr/lp url")
	}
	return init, nil
}

func (c *HTTPMijiaClient) DownloadQRImage(ctx context.Context, qrURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, qrURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.userAgent(""))
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download qr image HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxIconBytes))
}

func (c *HTTPMijiaClient) WaitQRLogin(ctx context.Context, lpURL string, timeout time.Duration) (*PassportLoginResult, error) {
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	deadline := time.Now().Add(timeout)
	lpClient := &http.Client{Timeout: timeout + 15*time.Second}
	currentLP := lpURL

	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, currentLP, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", c.userAgent(""))
		resp, err := lpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// Transient timeout during long polling: retry until overall deadline.
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Second):
				continue
			}
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxCloudRespBytes))
		resp.Body.Close()
		if readErr != nil {
			continue
		}
		m, parseErr := parseRawJSONMap(body)
		if parseErr != nil {
			continue
		}
		if pt := jsonMapString(m, "passToken"); pt != "" {
			return &PassportLoginResult{
				UserID:    jsonMapString(m, "userId"),
				CUserID:   jsonMapString(m, "cUserId"),
				PassToken: pt,
				Ssecurity: jsonMapString(m, "ssecurity"),
				Location:  jsonMapString(m, "location"),
				Nonce:     jsonMapInt64(m, "nonce"),
			}, nil
		}
		if nextLP := jsonMapString(m, "lp"); nextLP != "" {
			currentLP = nextLP
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return nil, context.DeadlineExceeded
}

func (c *HTTPMijiaClient) CompleteServiceLogin(ctx context.Context, creds *StoredCredentials, location string, nonce int64) (string, error) {
	if strings.TrimSpace(location) == "" {
		return "", errors.New("passport response missing location")
	}
	sign := computeClientSign(nonce, creds.Ssecurity)
	sep := "&"
	if !strings.Contains(location, "?") {
		sep = "?"
	}
	target := location + sep + "clientSign=" + url.QueryEscape(sign)

	jar, _ := cookiejar.New(nil)
	var captured string
	hc := &http.Client{
		Timeout: c.timeout,
		Jar:     jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 0 && via[len(via)-1].Response != nil {
				for _, ck := range via[len(via)-1].Response.Cookies() {
					if ck.Name == "serviceToken" && ck.Value != "" {
						captured = ck.Value
					}
				}
			}
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", c.userAgent(creds.DeviceID))
	req.AddCookie(&http.Cookie{Name: "passToken", Value: creds.PassToken})
	req.AddCookie(&http.Cookie{Name: "userId", Value: creds.UserID})

	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("complete service login: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))

	for _, ck := range resp.Cookies() {
		if ck.Name == "serviceToken" && ck.Value != "" {
			captured = ck.Value
		}
	}
	if captured == "" && resp.Request != nil && resp.Request.URL != nil {
		for _, ck := range jar.Cookies(resp.Request.URL) {
			if ck.Name == "serviceToken" && ck.Value != "" {
				captured = ck.Value
			}
		}
	}
	if captured == "" {
		return "", fmt.Errorf("serviceToken not returned (HTTP %d)", resp.StatusCode)
	}
	return captured, nil
}

func (c *HTTPMijiaClient) RenewSession(ctx context.Context, creds StoredCredentials) (StoredCredentials, error) {
	if creds.PassToken == "" || creds.UserID == "" {
		return creds, ErrSessionExpired
	}
	u := passportBaseURL + "/pass/serviceLogin?sid=xiaomiio&_json=true"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return creds, err
	}
	req.Header.Set("User-Agent", c.userAgent(creds.DeviceID))
	req.AddCookie(&http.Cookie{Name: "passToken", Value: creds.PassToken})
	req.AddCookie(&http.Cookie{Name: "userId", Value: creds.UserID})
	req.AddCookie(&http.Cookie{Name: "deviceId", Value: creds.DeviceID})
	req.AddCookie(&http.Cookie{Name: "uDevId", Value: creds.DeviceID})

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return creds, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCloudRespBytes))
	if err != nil {
		return creds, err
	}
	m, err := parseRawJSONMap(body)
	if err != nil {
		return creds, err
	}
	location := jsonMapString(m, "location")
	ssecurity := jsonMapString(m, "ssecurity")
	nonce := jsonMapInt64(m, "nonce")
	if location == "" || ssecurity == "" {
		return creds, ErrSessionExpired
	}
	updated := creds
	if pt := jsonMapString(m, "passToken"); pt != "" {
		updated.PassToken = pt
	}
	updated.Ssecurity = ssecurity
	st, err := c.CompleteServiceLogin(ctx, &updated, location, nonce)
	if err != nil {
		return creds, fmt.Errorf("%w: %v", ErrSessionExpired, err)
	}
	updated.ServiceToken = st
	return updated, nil
}

// callCloud executes a strictly read-only RC4-encrypted POST request to MiHome Cloud.
func (c *HTTPMijiaClient) callCloud(ctx context.Context, country string, creds StoredCredentials, uri string, payload any) (json.RawMessage, error) {
	plain, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	nonce, err := makeCloudNonce(time.Now(), rand.Reader)
	if err != nil {
		return nil, err
	}
	sn, err := computeSignedNonce(creds.Ssecurity, nonce)
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(sn)
	if err != nil {
		return nil, err
	}
	params := map[string]string{"data": string(plain)}
	params["rc4_hash__"] = computeEncSignature(uri, http.MethodPost, sn, params)

	encrypted := make(map[string]string, len(params))
	for k, v := range params {
		ct, err := rc4Drop1024(key, []byte(v))
		if err != nil {
			return nil, err
		}
		encrypted[k] = base64.StdEncoding.EncodeToString(ct)
	}
	sig := computeEncSignature(uri, http.MethodPost, sn, encrypted)

	form := url.Values{}
	for k, v := range encrypted {
		form.Set(k, v)
	}
	form.Set("_nonce", nonce)
	form.Set("signature", sig)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cloudBaseURL(country)+uri, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", c.userAgent(creds.DeviceID))
	req.Header.Set("x-xiaomi-protocal-flag-cli", "PROTOCAL-HTTP2")
	req.Header.Set("MIOT-ENCRYPT-ALGORITHM", "ENCRYPT-RC4")
	req.Header.Set("Accept-Encoding", "identity")

	req.AddCookie(&http.Cookie{Name: "userId", Value: creds.UserID})
	req.AddCookie(&http.Cookie{Name: "serviceToken", Value: creds.ServiceToken})
	req.AddCookie(&http.Cookie{Name: "yetAnotherServiceToken", Value: creds.ServiceToken})
	req.AddCookie(&http.Cookie{Name: "PassportDeviceId", Value: creds.DeviceID})
	for _, kv := range [][2]string{
		{"locale", "zh_CN"},
		{"timezone", "GMT+08:00"},
		{"is_daylight", "0"},
		{"dst_offset", "0"},
		{"channel", "MI_APP_STORE"},
	} {
		req.AddCookie(&http.Cookie{Name: kv[0], Value: kv[1]})
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCloudRespBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, ErrUnauthorized
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, parseCloudRateLimitError(uri, resp.Header.Get("Retry-After"), raw, time.Now())
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("mijia cloud HTTP %d", resp.StatusCode)
	}
	trimmed := strings.TrimSpace(string(raw))
	if len(trimmed) > 0 && trimmed[0] != '{' {
		ct, err := base64.StdEncoding.DecodeString(trimmed)
		if err != nil {
			return nil, fmt.Errorf("decode encrypted cloud response: %w", err)
		}
		raw, err = rc4Drop1024(key, ct)
		if err != nil {
			return nil, err
		}
	}
	var env struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Result  json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("unmarshal cloud response: %w", err)
	}
	if env.Code != 0 {
		if env.Code == 3 || env.Code == -3 || env.Code == 401 {
			return nil, ErrUnauthorized
		}
		return nil, fmt.Errorf("mijia cloud error code %d: %s", env.Code, env.Message)
	}
	return env.Result, nil
}

func (c *HTTPMijiaClient) GetHomes(ctx context.Context, country string, creds StoredCredentials) ([]CloudHome, error) {
	res, err := c.callCloud(ctx, country, creds, "/v2/homeroom/gethome", map[string]any{
		"fg":              true,
		"fetch_share":     true,
		"fetch_share_dev": true,
		"limit":           300,
		"app_ver":         7,
	})
	if err != nil {
		return nil, err
	}
	var parsed struct {
		HomeList []CloudHome `json:"homelist"`
	}
	if err := json.Unmarshal(res, &parsed); err != nil {
		return nil, err
	}
	return parsed.HomeList, nil
}

func (c *HTTPMijiaClient) GetDeviceListPage(ctx context.Context, country string, creds StoredCredentials) ([]CloudDevice, error) {
	var all []CloudDevice
	startDID := ""
	for page := 0; page < 20; page++ {
		payload := map[string]any{
			"limit":     200,
			"get_split": true,
		}
		if startDID != "" {
			payload["start_did"] = startDID
		}
		res, err := c.callCloud(ctx, country, creds, "/v2/home/device_list_page", payload)
		if err != nil {
			return nil, err
		}
		var parsed struct {
			HasMore      bool             `json:"has_more"`
			NextStartDID string           `json:"next_start_did"`
			List         []map[string]any `json:"list"`
		}
		if err := json.Unmarshal(res, &parsed); err != nil {
			return nil, err
		}
		for _, item := range parsed.List {
			did := anyString(item["did"])
			if did == "" {
				continue
			}
			var rssiPtr *int
			if v, ok := anyFloat(item["rssi"]); ok && int(v) != 0 {
				r := int(v)
				rssiPtr = &r
			}
			fw := ""
			if extra, ok := item["extra"].(map[string]any); ok {
				fw = anyString(extra["fw_version"])
				if mcu := anyString(extra["mcu_version"]); fw != "" && mcu != "" {
					fw = fw + "." + mcu
				}
			}
			online, _ := item["isOnline"].(bool)
			all = append(all, CloudDevice{
				DID:             did,
				Name:            anyString(item["name"]),
				Model:           anyString(item["model"]),
				SpecType:        anyString(item["spec_type"]),
				IsOnline:        online,
				RSSI:            rssiPtr,
				FirmwareVersion: fw,
				LocalIP:         anyString(item["localip"]),
				SSID:            anyString(item["ssid"]),
				IconURL:         anyString(item["icon_real"]),
			})
		}
		if !parsed.HasMore || parsed.NextStartDID == "" || parsed.NextStartDID == startDID {
			break
		}
		startDID = parsed.NextStartDID
	}
	return all, nil
}

func (c *HTTPMijiaClient) GetConsumables(ctx context.Context, country string, creds StoredCredentials, homeID, ownerID int64) ([]ConsumableItem, error) {
	res, err := c.callCloud(ctx, country, creds, "/v2/home/consumable_items", map[string]any{
		"home_id":  homeID,
		"owner_id": ownerID,
	})
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Items []struct {
			DID         string `json:"did"`
			Name        string `json:"name"`
			Details     []struct {
				Description string `json:"description"`
				Value       any    `json:"value"`
			} `json:"details"`
		} `json:"items"`
	}
	if err := json.Unmarshal(res, &parsed); err != nil {
		return nil, nil
	}
	out := make([]ConsumableItem, 0)
	for _, it := range parsed.Items {
		for _, d := range it.Details {
			var pct *float64
			if v, ok := anyFloat(d.Value); ok {
				val := v
				pct = &val
			}
			out = append(out, ConsumableItem{
				HomeID:       strconv.FormatInt(homeID, 10),
				DID:          it.DID,
				DeviceName:   it.Name,
				Description:  d.Description,
				RemainingPct: pct,
				RawValue:     fmt.Sprint(d.Value),
			})
		}
	}
	return out, nil
}

func (c *HTTPMijiaClient) GetMIoTProps(ctx context.Context, country string, creds StoredCredentials, reqs []MIoTPropRequest) ([]MIoTPropResult, error) {
	if len(reqs) == 0 {
		return nil, nil
	}
	out := make([]MIoTPropResult, 0, len(reqs))
	const chunkSize = 15
	const chunkDelay = 200 * time.Millisecond
	for i := 0; i < len(reqs); i += chunkSize {
		if i > 0 {
			timer := time.NewTimer(chunkDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return out, ctx.Err()
			case <-timer.C:
			}
		}
		end := i + chunkSize
		if end > len(reqs) {
			end = len(reqs)
		}
		res, err := c.callCloud(ctx, country, creds, "/miotspec/prop/get", map[string]any{
			"params": reqs[i:end],
		})
		if err != nil {
			return out, err
		}
		var batch []MIoTPropResult
		if err := json.Unmarshal(res, &batch); err != nil {
			return out, err
		}
		out = append(out, batch...)
	}
	return out, nil
}

func (c *HTTPMijiaClient) GetUserDeviceData(ctx context.Context, country string, creds StoredCredentials, did, key string, startUnix, endUnix int64, limit int) ([]CloudDataPoint, error) {
	if limit <= 0 || limit > 300 {
		limit = 300
	}
	res, err := c.callCloud(ctx, country, creds, "/user/get_user_device_data", map[string]any{
		"uid":        creds.UserID,
		"did":        did,
		"type":       "prop",
		"key":        key,
		"time_start": startUnix,
		"time_end":   endUnix,
		"limit":      limit,
	})
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Time  int64  `json:"time"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(res, &rows); err != nil {
		return nil, err
	}
	out := make([]CloudDataPoint, 0, len(rows))
	for _, r := range rows {
		vals := parseNumericArrayString(r.Value)
		out = append(out, CloudDataPoint{
			Time:   r.Time,
			Values: vals,
			Raw:    r.Value,
		})
	}
	return out, nil
}

func (c *HTTPMijiaClient) GetUserStatistics(ctx context.Context, country string, creds StoredCredentials, did, dataType, key string, startUnix, endUnix int64, limit int) ([]CloudStatPoint, error) {
	if limit <= 0 || limit > 300 {
		limit = 300
	}
	res, err := c.callCloud(ctx, country, creds, "/v2/user/statistics", map[string]any{
		"did":        did,
		"data_type":  dataType,
		"key":        key,
		"time_start": startUnix,
		"time_end":   endUnix,
		"limit":      limit,
	})
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Time  int64  `json:"time"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(res, &rows); err != nil {
		return nil, err
	}
	out := make([]CloudStatPoint, 0, len(rows))
	for _, r := range rows {
		vals := parseNumericArrayString(r.Value)
		out = append(out, CloudStatPoint{
			Time:   r.Time,
			Values: vals,
			Raw:    r.Value,
		})
	}
	return out, nil
}

func (c *HTTPMijiaClient) FetchMIoTSpec(ctx context.Context, specType string) (*MIoTSpecDoc, error) {
	if strings.TrimSpace(specType) == "" {
		return nil, errors.New("empty spec type")
	}
	c.specMu.RLock()
	if hit, ok := c.specCache[specType]; ok && time.Since(hit.fetchedAt) < 12*time.Hour {
		c.specMu.RUnlock()
		return hit.doc, nil
	}
	c.specMu.RUnlock()

	u := miotSpecBaseURL + "/miot-spec-v2/instance?type=" + url.QueryEscape(specType)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("miot-spec HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCloudRespBytes))
	if err != nil {
		return nil, err
	}
	var raw struct {
		Type     string `json:"type"`
		Services []struct {
			IID         int    `json:"iid"`
			Type        string `json:"type"`
			Description string `json:"description"`
			Properties  []struct {
				IID         int      `json:"iid"`
				Type        string   `json:"type"`
				Description string   `json:"description"`
				Format      string   `json:"format"`
				Unit        string   `json:"unit"`
				Access      []string `json:"access"`
			} `json:"properties"`
		} `json:"services"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	doc := &MIoTSpecDoc{Type: raw.Type}
	for _, svc := range raw.Services {
		for _, prop := range svc.Properties {
			doc.Properties = append(doc.Properties, MIoTSpecProperty{
				SIID:        svc.IID,
				PIID:        prop.IID,
				ServiceType: svc.Type,
				ServiceDesc: svc.Description,
				PropType:    prop.Type,
				PropDesc:    prop.Description,
				Format:      prop.Format,
				Unit:        prop.Unit,
				Access:      prop.Access,
			})
		}
	}
	c.specMu.Lock()
	if len(c.specCache) >= mijiaMaxSpecCacheEntries {
		for k := range c.specCache {
			delete(c.specCache, k)
			break
		}
	}
	c.specCache[specType] = cachedSpec{doc: doc, fetchedAt: time.Now()}
	c.specMu.Unlock()
	return doc, nil
}

var productImgPattern = regexp.MustCompile(`https?://[^"'\\\s<>]+iotweb-product-center/[^"'\\\s<>]+\.(?:png|jpg|jpeg|webp)(?:\?[^"'\\\s<>]*)?`)

func (c *HTTPMijiaClient) FetchProductIconURL(ctx context.Context, model string) (string, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		return "", nil
	}
	c.iconMu.RLock()
	if hit, ok := c.iconCache[model]; ok && time.Since(hit.fetchedAt) < 24*time.Hour {
		c.iconMu.RUnlock()
		return hit.url, nil
	}
	c.iconMu.RUnlock()

	u := miotSpecHomeBase + "/spec/" + url.PathEscape(model)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; YukiDeck/1.0)")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return "", err
	}
	found := productImgPattern.FindString(string(body))
	found = strings.ReplaceAll(found, `\u0026`, "&")
	found = strings.ReplaceAll(found, "&amp;", "&")
	c.iconMu.Lock()
	if len(c.iconCache) >= mijiaMaxIconCacheEntries {
		for k := range c.iconCache {
			delete(c.iconCache, k)
			break
		}
	}
	c.iconCache[model] = cachedIconURL{url: found, fetchedAt: time.Now()}
	c.iconMu.Unlock()
	return found, nil
}

func isAllowedIconHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	return strings.HasSuffix(h, ".xiaomi.com") ||
		strings.HasSuffix(h, ".mi-img.com") ||
		strings.HasSuffix(h, ".appmifile.com") ||
		strings.HasSuffix(h, ".mi.com")
}

func (c *HTTPMijiaClient) DownloadIcon(ctx context.Context, iconURL string) ([]byte, string, error) {
	parsed, err := url.Parse(iconURL)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") {
		return nil, "", errors.New("invalid icon url")
	}
	if !isAllowedIconHost(parsed.Hostname()) {
		return nil, "", errors.New("icon host not allowed")
	}
	iconClient := httpx.NewSafeHTTPClient(10*time.Second, func(req *http.Request, via []*http.Request) error {
		if err := httpx.CheckHTTPSRedirect(req, via); err != nil {
			return err
		}
		if !isAllowedIconHost(req.URL.Hostname()) {
			return errors.New("icon redirect host not allowed")
		}
		return nil
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, iconURL, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := iconClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("download icon HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxIconBytes))
	if err != nil {
		return nil, "", err
	}
	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	if !strings.HasPrefix(ct, "image/") {
		ct = http.DetectContentType(data)
		if !strings.HasPrefix(ct, "image/") {
			return nil, "", errors.New("upstream icon is not an image")
		}
	}
	return data, ct, nil
}

// --- JSON Parsing Helpers ---

func parseRawJSONMap(b []byte) (map[string]json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(stripJSONPrefix(b), &m); err != nil {
		return nil, err
	}
	return m, nil
}

func jsonMapString(m map[string]json.RawMessage, key string) string {
	raw, ok := m[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	if n := jsonMapInt64(m, key); n != 0 {
		return strconv.FormatInt(n, 10)
	}
	return ""
}

func jsonMapInt64(m map[string]json.RawMessage, key string) int64 {
	raw, ok := m[key]
	if !ok {
		return 0
	}
	var n json.Number
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&n); err != nil {
		return 0
	}
	v, _ := strconv.ParseInt(string(n), 10, 64)
	return v
}

func anyString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func anyFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func parseNumericArrayString(raw string) []float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var arr []any
	if err := json.Unmarshal([]byte(raw), &arr); err == nil {
		out := make([]float64, 0, len(arr))
		for _, item := range arr {
			if f, ok := anyFloat(item); ok {
				out = append(out, f)
			}
		}
		return out
	}
	if f, ok := anyFloat(raw); ok {
		return []float64{f}
	}
	return nil
}
