package urlvalidator

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type ValidationOptions struct {
	AllowedHosts     []string
	RequireAllowlist bool
	AllowPrivate     bool
}

// ValidateHTTPURL validates an outbound HTTP/HTTPS URL.
//
// It provides a single validation entry point that supports:
// - scheme 校验（https 或可选允许 http）
// - 可选 allowlist（支持 *.example.com 通配）
// - allow_private_hosts 策略（阻断 localhost/私网字面量 IP）
//
// 注意：DNS Rebinding 防护（解析后 IP 校验）应在实际发起请求时执行，避免 TOCTOU。
func ValidateHTTPURL(raw string, allowInsecureHTTP bool, opts ValidationOptions) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("url is required")
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("invalid url: %s", trimmed)
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && (!allowInsecureHTTP || scheme != "http") {
		return "", fmt.Errorf("invalid url scheme: %s", parsed.Scheme)
	}

	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host == "" {
		return "", errors.New("invalid host")
	}
	if IsCloudMetadataHost(host) {
		return "", fmt.Errorf("host is not allowed: %s", host)
	}
	if !opts.AllowPrivate && isBlockedHost(host) {
		return "", fmt.Errorf("host is not allowed: %s", host)
	}

	if port := parsed.Port(); port != "" {
		num, err := strconv.Atoi(port)
		if err != nil || num <= 0 || num > 65535 {
			return "", fmt.Errorf("invalid port: %s", port)
		}
	}

	allowlist := normalizeAllowlist(opts.AllowedHosts)
	if opts.RequireAllowlist && len(allowlist) == 0 {
		return "", errors.New("allowlist is not configured")
	}
	if len(allowlist) > 0 && !isAllowedHost(host, allowlist) {
		return "", fmt.Errorf("host is not allowed: %s", host)
	}

	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawPath = ""
	return strings.TrimRight(parsed.String(), "/"), nil
}

func ValidateURLFormat(raw string, allowInsecureHTTP bool) (string, error) {
	// 最小格式校验：仅保证 URL 可解析且 scheme 合规，不做白名单/私网/SSRF 校验
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("url is required")
	}

	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("invalid url: %s", trimmed)
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && (!allowInsecureHTTP || scheme != "http") {
		return "", fmt.Errorf("invalid url scheme: %s", parsed.Scheme)
	}

	host := strings.TrimSpace(parsed.Hostname())
	if host == "" {
		return "", errors.New("invalid host")
	}

	if port := parsed.Port(); port != "" {
		num, err := strconv.Atoi(port)
		if err != nil || num <= 0 || num > 65535 {
			return "", fmt.Errorf("invalid port: %s", port)
		}
	}

	return strings.TrimRight(trimmed, "/"), nil
}

func ValidateHTTPSURL(raw string, opts ValidationOptions) (string, error) {
	return ValidateHTTPURL(raw, false, opts)
}

// ValidateResolvedIP 验证 DNS 解析后的 IP 地址是否安全
// 用于防止 DNS Rebinding 攻击：在实际 HTTP 请求时调用此函数验证解析后的 IP
func ValidateResolvedIP(host string) error {
	host = strings.ToLower(strings.TrimSpace(host))
	if host == "" {
		return errors.New("host is empty")
	}
	if IsCloudMetadataHost(host) {
		return fmt.Errorf("host %s is not allowed", host)
	}
	if ip := net.ParseIP(host); ip != nil {
		if IsDisallowedIP(ip) {
			return fmt.Errorf("resolved ip %s is not allowed", ip.String())
		}
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil {
		return fmt.Errorf("dns resolution failed: %w", err)
	}
	if len(ips) == 0 {
		return fmt.Errorf("dns resolution returned no ips for %s", host)
	}

	for _, ip := range ips {
		if IsDisallowedIP(ip) {
			return fmt.Errorf("resolved ip %s is not allowed", ip.String())
		}
	}
	return nil
}

var (
	cloudMetadataIPs = []net.IP{
		net.ParseIP("169.254.169.254"), // AWS / GCP / Azure / OpenStack / DigitalOcean IMDS
		net.ParseIP("100.100.100.200"), // Alibaba Cloud ECS IMDS
		net.ParseIP("169.254.170.2"),   // AWS ECS task metadata
		net.ParseIP("fd00:ec2::254"),   // AWS IPv6 IMDS
	}
	disallowedExtraCIDRs = mustParseCIDRs(
		"100.64.0.0/10", // RFC 6598 Shared Address Space (Alibaba Cloud metadata & internal)
		"0.0.0.0/8",     // RFC 1122 "this network"
		"192.0.0.0/24",  // RFC 6890 IETF protocol assignments
		"198.18.0.0/15", // RFC 2544 benchmarking
		"240.0.0.0/4",   // Reserved + limited broadcast 255.255.255.255
		"100::/64",      // RFC 6666 IPv6 discard-only
	)
)

func mustParseCIDRs(cidrs ...string) []*net.IPNet {
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, raw := range cidrs {
		_, ipNet, err := net.ParseCIDR(raw)
		if err != nil {
			panic(fmt.Sprintf("urlvalidator: invalid CIDR %q: %v", raw, err))
		}
		nets = append(nets, ipNet)
	}
	return nets
}

func normalizeIP(ip net.IP) net.IP {
	if ip == nil {
		return nil
	}
	if v4 := ip.To4(); v4 != nil {
		return v4
	}
	return ip
}

// IsCloudMetadataIP reports whether ip is a known cloud instance metadata endpoint
// (AWS/GCP/Azure 169.254.169.254, Alibaba Cloud 100.100.100.200, ECS 169.254.170.2,
// AWS IPv6 fd00:ec2::254). These are unconditionally blocked even when private hosts
// are allowed.
func IsCloudMetadataIP(ip net.IP) bool {
	ip = normalizeIP(ip)
	if ip == nil {
		return false
	}
	for _, target := range cloudMetadataIPs {
		if target != nil && ip.Equal(target) {
			return true
		}
	}
	return false
}

// IsCloudMetadataHost reports whether host is a well-known cloud metadata hostname
// or literal metadata IP address.
func IsCloudMetadataHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	switch host {
	case "metadata.google.internal", "metadata.goog", "metadata.azure.internal", "metadata.aliyun.internal", "instance-data":
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return IsCloudMetadataIP(ip)
	}
	return false
}

// IsDisallowedIP reports whether ip falls into loopback, private, link-local,
// multicast, unspecified, CGNAT/Alibaba metadata (100.64.0.0/10), or other
// non-public reserved ranges.
func IsDisallowedIP(ip net.IP) bool {
	ip = normalizeIP(ip)
	if ip == nil {
		return true
	}
	if IsCloudMetadataIP(ip) {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, cidr := range disallowedExtraCIDRs {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}

// SafeDialContext wraps baseDialer with dial-time DNS resolution, IP validation,
// and direct IP dialing to prevent DNS rebinding TOCTOU attacks while preserving
// TLS SNI (http.Transport sets ServerName from the original URL host).
// Cloud metadata endpoints are ALWAYS blocked even when allowPrivate is true.
func SafeDialContext(baseDialer *net.Dialer, allowPrivate bool) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if baseDialer == nil {
		baseDialer = &net.Dialer{Timeout: 10 * time.Second}
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
		}
		trimmedHost := strings.TrimSpace(host)
		if IsCloudMetadataHost(trimmedHost) {
			return nil, fmt.Errorf("dial to cloud metadata host %s is not allowed", trimmedHost)
		}
		if literalIP := net.ParseIP(trimmedHost); literalIP != nil {
			if IsCloudMetadataIP(literalIP) {
				return nil, fmt.Errorf("dial to cloud metadata ip %s is not allowed", literalIP.String())
			}
			if !allowPrivate && IsDisallowedIP(literalIP) {
				return nil, fmt.Errorf("resolved ip %s is not allowed", literalIP.String())
			}
			return baseDialer.DialContext(ctx, network, net.JoinHostPort(literalIP.String(), port))
		}
		if !allowPrivate && isBlockedHost(strings.ToLower(trimmedHost)) {
			return nil, fmt.Errorf("host %s is not allowed", trimmedHost)
		}

		ips, err := net.DefaultResolver.LookupIP(ctx, "ip", trimmedHost)
		if err != nil {
			return nil, fmt.Errorf("dns resolution failed: %w", err)
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("dns resolution returned no ips for %s", trimmedHost)
		}
		for _, ip := range ips {
			if IsCloudMetadataIP(ip) {
				return nil, fmt.Errorf("resolved ip %s is not allowed", ip.String())
			}
			if !allowPrivate && IsDisallowedIP(ip) {
				return nil, fmt.Errorf("resolved ip %s is not allowed", ip.String())
			}
		}

		var lastErr error
		for _, ip := range ips {
			conn, dialErr := baseDialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

func normalizeAllowlist(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	normalized := make([]string, 0, len(values))
	for _, v := range values {
		entry := strings.ToLower(strings.TrimSpace(v))
		if entry == "" {
			continue
		}
		if host, _, err := net.SplitHostPort(entry); err == nil {
			entry = host
		}
		normalized = append(normalized, entry)
	}
	return normalized
}

func isAllowedHost(host string, allowlist []string) bool {
	for _, entry := range allowlist {
		if entry == "" {
			continue
		}
		if strings.HasPrefix(entry, "*.") {
			suffix := strings.TrimPrefix(entry, "*.")
			if host == suffix || strings.HasSuffix(host, "."+suffix) {
				return true
			}
			continue
		}
		if host == entry {
			return true
		}
	}
	return false
}

// IsBlockedHost 报告 host 是否为 localhost、*.localhost，或回环、私网、链路本地、未指定地址的字面量 IP。
// 只判断字面量，域名的解析结果由 ValidateResolvedIP 校验。
func IsBlockedHost(host string) bool {
	return isBlockedHost(strings.ToLower(strings.TrimSpace(host)))
}

func isBlockedHost(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || IsCloudMetadataHost(host) {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		if IsDisallowedIP(ip) {
			return true
		}
	}
	return false
}
