package probe

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"yukideck/internal/core/httpx"
)

const (
	geoHTTPTimeout  = 5 * time.Second
	geoMaxBodyBytes = 64 * 1024
)

type GeoResult struct {
	CountryCode string
	Region      string
	ASN         string
}

var countryNameMap = map[string]string{
	"CN": "中国",
	"HK": "中国香港",
	"TW": "中国台湾",
	"MO": "中国澳门",
	"JP": "日本",
	"KR": "韩国",
	"SG": "新加坡",
	"US": "美国",
	"CA": "加拿大",
	"GB": "英国",
	"DE": "德国",
	"FR": "法国",
	"NL": "荷兰",
	"RU": "俄罗斯",
	"AU": "澳大利亚",
	"IN": "印度",
	"MY": "马来西亚",
	"TH": "泰国",
	"VN": "越南",
	"PH": "菲律宾",
	"ID": "印度尼西亚",
	"CH": "瑞士",
	"SE": "瑞典",
	"FI": "芬兰",
	"NO": "挪威",
	"IT": "意大利",
	"ES": "西班牙",
	"PL": "波兰",
	"LU": "卢森堡",
	"IE": "爱尔兰",
	"TR": "土耳其",
	"AE": "阿联酋",
	"BR": "巴西",
	"ZA": "南非",
}

type GeoResolver interface {
	Lookup(ctx context.Context, ip string) (GeoResult, error)
}

type HTTPGeoResolver struct {
	client *http.Client
}

func NewHTTPGeoResolver() *HTTPGeoResolver {
	return &HTTPGeoResolver{
		client: httpx.NewSafeHTTPClient(geoHTTPTimeout, nil),
	}
}

func (r *HTTPGeoResolver) Lookup(ctx context.Context, ip string) (GeoResult, error) {
	parsed, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil || httpx.IsBlockedIP(parsed) {
		return GeoResult{}, fmt.Errorf("invalid or non-public ip %q", ip)
	}
	cleanIP := parsed.Unmap().String()

	if res, err := r.lookupIPSB(ctx, cleanIP); err == nil && res.Region != "" {
		return res, nil
	}
	return r.lookupIPWhois(ctx, cleanIP)
}

func (r *HTTPGeoResolver) lookupIPSB(ctx context.Context, ip string) (GeoResult, error) {
	endpoint := "https://api.ip.sb/geoip/" + url.PathEscape(ip)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return GeoResult{}, err
	}
	req.Header.Set("User-Agent", "YukiDeck-Probe/1.0")
	req.Header.Set("Accept", "application/json")

	resp, err := r.client.Do(req)
	if err != nil {
		return GeoResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return GeoResult{}, fmt.Errorf("ip.sb status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, geoMaxBodyBytes))
	if err != nil {
		return GeoResult{}, err
	}

	var raw struct {
		CountryCode     string `json:"country_code"`
		Country         string `json:"country"`
		Region          string `json:"region"`
		City            string `json:"city"`
		ASN             int    `json:"asn"`
		ASNOrganization string `json:"asn_organization"`
		Organization    string `json:"organization"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return GeoResult{}, err
	}

	region := formatGeoRegion(raw.CountryCode, raw.City, raw.Region, raw.Country)
	org := strings.TrimSpace(raw.ASNOrganization)
	if org == "" {
		org = strings.TrimSpace(raw.Organization)
	}
	asn := formatASN(raw.ASN, org)
	return GeoResult{
		CountryCode: normalizeGeoCountryCode(raw.CountryCode),
		Region:      truncateString(region, 80),
		ASN:         truncateString(asn, 120),
	}, nil
}

func (r *HTTPGeoResolver) lookupIPWhois(ctx context.Context, ip string) (GeoResult, error) {
	endpoint := "https://ipwho.is/" + url.PathEscape(ip)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return GeoResult{}, err
	}
	req.Header.Set("User-Agent", "YukiDeck-Probe/1.0")
	req.Header.Set("Accept", "application/json")

	resp, err := r.client.Do(req)
	if err != nil {
		return GeoResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return GeoResult{}, fmt.Errorf("ipwho.is status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, geoMaxBodyBytes))
	if err != nil {
		return GeoResult{}, err
	}

	var raw struct {
		Success     bool   `json:"success"`
		CountryCode string `json:"country_code"`
		Country     string `json:"country"`
		Region      string `json:"region"`
		City        string `json:"city"`
		Connection  struct {
			ASN int    `json:"asn"`
			Org string `json:"org"`
			ISP string `json:"isp"`
		} `json:"connection"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return GeoResult{}, err
	}
	if !raw.Success {
		return GeoResult{}, fmt.Errorf("ipwho.is lookup unsuccessful")
	}

	region := formatGeoRegion(raw.CountryCode, raw.City, raw.Region, raw.Country)
	org := strings.TrimSpace(raw.Connection.Org)
	if org == "" {
		org = strings.TrimSpace(raw.Connection.ISP)
	}
	asn := formatASN(raw.Connection.ASN, org)
	return GeoResult{
		CountryCode: normalizeGeoCountryCode(raw.CountryCode),
		Region:      truncateString(region, 80),
		ASN:         truncateString(asn, 120),
	}, nil
}

func normalizeGeoCountryCode(raw string) string {
	cc := strings.ToUpper(strings.TrimSpace(raw))
	if len(cc) != 2 {
		return ""
	}
	for i := 0; i < 2; i++ {
		if cc[i] < 'A' || cc[i] > 'Z' {
			return ""
		}
	}
	return cc
}

func formatGeoRegion(countryCode, city, region, country string) string {
	cc := strings.ToUpper(strings.TrimSpace(countryCode))
	countryLabel := countryNameMap[cc]
	if countryLabel == "" {
		countryLabel = strings.TrimSpace(country)
	}
	if countryLabel == "" {
		countryLabel = cc
	}
	// City-states / SARs don't need redundant "中国香港 · Hong Kong" or "新加坡 · Singapore"
	if cc == "HK" || cc == "MO" || cc == "SG" {
		return countryLabel
	}
	sub := strings.TrimSpace(city)
	if sub == "" {
		sub = strings.TrimSpace(region)
	}
	if sub != "" && !strings.EqualFold(sub, country) && !strings.EqualFold(sub, countryLabel) {
		if countryLabel != "" {
			return countryLabel + " · " + sub
		}
		return sub
	}
	return countryLabel
}

func formatASN(asn int, org string) string {
	org = strings.TrimSpace(org)
	if asn > 0 && org != "" {
		return fmt.Sprintf("AS%d %s", asn, org)
	}
	if asn > 0 {
		return fmt.Sprintf("AS%d", asn)
	}
	return org
}

func NormalizePublicIP(raw string, wantIPv6 bool) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return ""
	}
	addr = addr.Unmap()
	if httpx.IsBlockedIP(addr) {
		return ""
	}
	if wantIPv6 != addr.Is6() {
		return ""
	}
	return addr.String()
}

func ClassifyClientIP(raw string) (ipv4, ipv6 string, isLAN bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", false
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return "", "", false
	}
	addr = addr.Unmap()
	if httpx.IsBlockedIP(addr) {
		return "", "", true
	}
	if addr.Is6() {
		return "", addr.String(), false
	}
	return addr.String(), "", false
}

func MaskIPv4(ip string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return ""
	}
	addr = addr.Unmap()
	if !addr.Is4() {
		return ""
	}
	b := addr.As4()
	return fmt.Sprintf("%d.%d.*.*", b[0], b[1])
}

func MaskIPv6(ip string) string {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return ""
	}
	addr = addr.Unmap()
	if !addr.Is6() {
		return ""
	}
	b := addr.As16()
	g0 := uint16(b[0])<<8 | uint16(b[1])
	g1 := uint16(b[2])<<8 | uint16(b[3])
	return fmt.Sprintf("%x:%x::*", g0, g1)
}
