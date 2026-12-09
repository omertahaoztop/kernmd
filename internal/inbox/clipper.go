package inbox

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

const (
	maxClipBytes     = 2 << 20
	maxClipRedirects = 5
	clipTimeout      = 10 * time.Second
)

var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

type clippedPage struct {
	FinalURL string
	Title    string
	Text     string
}

func fetchAndExtractURL(ctx context.Context, baseClient *http.Client, rawURL string, allowLoopback bool) (clippedPage, error) {
	parsedURL, err := validateClipURL(rawURL, allowLoopback)
	if err != nil {
		return clippedPage{}, err
	}

	reqCtx := ctx
	var cancel context.CancelFunc
	if deadline, hasDeadline := ctx.Deadline(); !hasDeadline || time.Until(deadline) > clipTimeout {
		reqCtx, cancel = context.WithTimeout(ctx, clipTimeout)
		defer cancel()
	}

	client := buildSafeHTTPClient(baseClient, allowLoopback)
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, parsedURL.String(), nil)
	if err != nil {
		return clippedPage{}, fmt.Errorf("%w: %v", ErrSSRFBlocked, err)
	}
	req.Header.Set("User-Agent", "kernmd-clipper/1.0")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain,text/markdown;q=0.9,*/*;q=0.1")

	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ErrSSRFBlocked) {
			return clippedPage{}, err
		}
		return clippedPage{}, fmt.Errorf("fetch url %q: %w", parsedURL.String(), err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return clippedPage{}, fmt.Errorf("fetch url %q: unexpected status %d", parsedURL.String(), resp.StatusCode)
	}

	if resp.ContentLength > maxClipBytes {
		return clippedPage{}, fmt.Errorf("%w: content-length %d exceeds %d bytes", ErrPayloadTooLarge, resp.ContentLength, maxClipBytes)
	}

	limited := io.LimitReader(resp.Body, maxClipBytes+1)
	bodyBytes, err := io.ReadAll(limited)
	if err != nil {
		return clippedPage{}, fmt.Errorf("read url body %q: %w", parsedURL.String(), err)
	}
	if len(bodyBytes) > maxClipBytes {
		return clippedPage{}, fmt.Errorf("%w: response body exceeds %d bytes", ErrPayloadTooLarge, maxClipBytes)
	}

	finalURL := parsedURL.String()
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}

	ct := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Type")))
	rawBody := string(bodyBytes)
	if isHTMLContent(ct, rawBody) {
		title, text := extractHTMLTitleAndText(rawBody)
		return clippedPage{
			FinalURL: finalURL,
			Title:    title,
			Text:     text,
		}, nil
	}

	if ct == "" || strings.HasPrefix(ct, "text/") || strings.Contains(ct, "json") || strings.Contains(ct, "xml") {
		clean := normalizePlainText(rawBody)
		return clippedPage{
			FinalURL: finalURL,
			Title:    "",
			Text:     clean,
		}, nil
	}

	return clippedPage{}, fmt.Errorf("%w: unsupported content-type %q", ErrDisallowedAsset, ct)
}

func buildSafeHTTPClient(baseClient *http.Client, allowLoopback bool) *http.Client {
	dialer := &net.Dialer{
		Timeout:   clipTimeout,
		KeepAlive: 30 * time.Second,
		Control: func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return fmt.Errorf("%w: invalid remote address %q", ErrSSRFBlocked, address)
			}
			addr, err := netip.ParseAddr(host)
			if err != nil {
				return fmt.Errorf("%w: invalid remote ip %q", ErrSSRFBlocked, host)
			}
			return validateIP(addr, allowLoopback)
		},
	}

	// Disable keep-alives so redirected requests cannot reuse a socket across IP checks.
	var transport http.RoundTripper = &http.Transport{
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   clipTimeout,
		ResponseHeaderTimeout: clipTimeout,
		DisableKeepAlives:     true,
	}
	if baseClient != nil && baseClient.Transport != nil {
		transport = baseClient.Transport
	}

	timeout := clipTimeout
	if baseClient != nil && baseClient.Timeout > 0 && baseClient.Timeout < timeout {
		timeout = baseClient.Timeout
	}

	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxClipRedirects {
				return fmt.Errorf("%w: exceeded %d redirects", ErrSSRFBlocked, maxClipRedirects)
			}
			if _, err := validateClipURL(req.URL.String(), allowLoopback); err != nil {
				return err
			}
			return nil
		},
	}
}

func validateClipURL(rawURL string, allowLoopback bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty url", ErrSSRFBlocked)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: malformed url: %v", ErrSSRFBlocked, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("%w: scheme %q not allowed", ErrSSRFBlocked, u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("%w: missing host", ErrSSRFBlocked)
	}

	lowerHost := strings.ToLower(host)
	if !allowLoopback && (lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost")) {
		return nil, fmt.Errorf("%w: host %q blocked", ErrSSRFBlocked, host)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if err := validateIP(addr, allowLoopback); err != nil {
			return nil, err
		}
	}
	return u, nil
}

func validateIP(addr netip.Addr, allowLoopback bool) error {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return fmt.Errorf("%w: invalid ip", ErrSSRFBlocked)
	}
	if allowLoopback && addr.IsLoopback() {
		return nil
	}
	if !addr.IsGlobalUnicast() ||
		addr.IsPrivate() ||
		addr.IsLoopback() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		cgnatPrefix.Contains(addr) {
		return fmt.Errorf("%w: ip %s is disallowed", ErrSSRFBlocked, addr.String())
	}
	return nil
}

func isHTMLContent(contentType, body string) bool {
	if strings.Contains(contentType, "text/html") || strings.Contains(contentType, "application/xhtml+xml") {
		return true
	}
	if contentType != "" {
		return false
	}
	trimmed := strings.ToLower(strings.TrimSpace(body))
	return strings.HasPrefix(trimmed, "<!doctype html") || strings.HasPrefix(trimmed, "<html")
}

var htmlBlockTags = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true,
	"br": true, "dd": true, "div": true, "dl": true, "dt": true,
	"figcaption": true, "figure": true, "footer": true, "form": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"header": true, "hr": true, "li": true, "main": true, "nav": true,
	"ol": true, "p": true, "pre": true, "section": true, "table": true,
	"td": true, "th": true, "tr": true, "ul": true,
}

func extractHTMLTitleAndText(raw string) (string, string) {
	var titleBuilder strings.Builder
	var textBuilder strings.Builder

	inTitle := false
	i := 0
	n := len(raw)

	for i < n {
		if raw[i] != '<' {
			nextTag := strings.IndexByte(raw[i:], '<')
			var seg string
			if nextTag < 0 {
				seg = raw[i:]
				i = n
			} else {
				seg = raw[i : i+nextTag]
				i += nextTag
			}
			decoded := html.UnescapeString(seg)
			if inTitle {
				titleBuilder.WriteString(decoded)
			} else {
				textBuilder.WriteString(decoded)
			}
			continue
		}

		if strings.HasPrefix(raw[i:], "<!--") {
			endComment := strings.Index(raw[i+4:], "-->")
			if endComment < 0 {
				break
			}
			i += 4 + endComment + 3
			continue
		}

		closeIdx := findTagEnd(raw, i+1)
		if closeIdx < 0 {
			break
		}

		tagBody := strings.TrimSpace(raw[i+1 : closeIdx])
		i = closeIdx + 1
		if tagBody == "" {
			continue
		}

		isClosing := strings.HasPrefix(tagBody, "/")
		if isClosing {
			tagBody = strings.TrimSpace(tagBody[1:])
		}
		tagName := parseTagName(tagBody)
		if tagName == "" {
			continue
		}

		if !isClosing && (tagName == "script" || tagName == "style" || tagName == "noscript" || tagName == "svg") {
			if !strings.HasSuffix(tagBody, "/") {
				i = skipUntilClosingTag(raw, i, tagName)
			}
			continue
		}

		if tagName == "title" {
			if isClosing {
				inTitle = false
			} else if !strings.HasSuffix(tagBody, "/") {
				inTitle = true
			}
			continue
		}

		if tagName == "head" {
			continue
		}

		if htmlBlockTags[tagName] {
			textBuilder.WriteByte('\n')
		} else {
			textBuilder.WriteByte(' ')
		}
	}

	title := collapseInlineWhitespace(titleBuilder.String())
	text := normalizePlainText(textBuilder.String())
	return title, text
}

func skipUntilClosingTag(raw string, start int, tagName string) int {
	lower := strings.ToLower(raw[start:])
	needle := "</" + tagName
	pos := 0
	for {
		idx := strings.Index(lower[pos:], needle)
		if idx < 0 {
			return len(raw)
		}
		after := pos + idx + len(needle)
		if after >= len(lower) {
			return len(raw)
		}
		ch := lower[after]
		if ch == '>' {
			return start + after + 1
		}
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
			if end := strings.IndexByte(lower[after:], '>'); end >= 0 {
				return start + after + end + 1
			}
			return len(raw)
		}
		pos = after
	}
}

func findTagEnd(s string, start int) int {
	var quote byte
	for i := start; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			continue
		}
		if ch == '>' {
			return i
		}
	}
	return -1
}

func parseTagName(tagBody string) string {
	end := 0
	for end < len(tagBody) {
		ch := tagBody[end]
		if ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' || ch == '/' {
			break
		}
		end++
	}
	return strings.ToLower(tagBody[:end])
}

func collapseInlineWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func normalizePlainText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var out []string
	blankRun := 0
	for line := range strings.SplitSeq(s, "\n") {
		cleaned := collapseInlineWhitespace(line)
		if cleaned == "" {
			if len(out) > 0 && blankRun == 0 {
				out = append(out, "")
				blankRun++
			}
			continue
		}
		blankRun = 0
		out = append(out, cleaned)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}
