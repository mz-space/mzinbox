package mail

import (
	"html"
	"net/url"
	"regexp"
	"strings"
)

var (
	// Matches a 4-8 digit code (optionally split "123 456" / "123-456") near a
	// code keyword, or a 6-8 character mixed alphanumeric code right after one.
	codeWordRe  = regexp.MustCompile(`(?i)(code|otp|pin|passcode|verification|verify|security|one[- ]time|mã|xác (nhận|minh)|код|código|codice|驗證|验证|認証)`)
	digitCodeRe = regexp.MustCompile(`(?:^|[^\d\w])(\d{3}[ -]?\d{3}|\d{4,8})(?:[^\d\w]|$)`)
	alnumCodeRe = regexp.MustCompile(`(?i)(?:code|otp|pin|mã)[^A-Za-z0-9]{1,12}([A-Z0-9]{6,8})\b`)
	hrefRe      = regexp.MustCompile(`(?i)href\s*=\s*["']([^"']+)["']`)
	urlRe       = regexp.MustCompile(`https?://[^\s<>"')\]]+`)
	linkWordRe  = regexp.MustCompile(`(?i)(verif|confirm|activat|validat|magic|login|sign[-_]?in|reset|token|auth|invite|xac-?nhan)`)
	yearLikeRe  = regexp.MustCompile(`^(19|20)\d\d$`)
)

// ExtractCode returns a likely one-time verification code, or "".
func ExtractCode(subject, text, htmlBody string) string {
	body := text
	if strings.TrimSpace(body) == "" {
		body = html.UnescapeString(tagRe.ReplaceAllString(htmlBody, " "))
	}
	body = spaceRe.ReplaceAllString(body, " ")
	subject = spaceRe.ReplaceAllString(subject, " ")
	inBody := codeWordRe.FindStringIndex(body)
	if inBody == nil && !codeWordRe.MatchString(subject) {
		return ""
	}
	var wins []string
	if inBody != nil {
		wins = append(wins, body[max(0, inBody[0]-60):min(len(body), inBody[1]+120)])
	}
	wins = append(wins, body[:min(len(body), 1500)], subject)
	for _, win := range wins {
		if m := alnumCodeRe.FindStringSubmatch(win); m != nil && strings.ContainsAny(m[1], "0123456789") && m[1] != strings.ToLower(m[1]) {
			return m[1]
		}
		for _, m := range digitCodeRe.FindAllStringSubmatch(win, -1) {
			c := strings.NewReplacer(" ", "", "-", "").Replace(m[1])
			if yearLikeRe.MatchString(c) {
				continue
			}
			return c
		}
	}
	return ""
}

// ExtractLink returns the most likely verification or sign-in link, or "".
func ExtractLink(text, htmlBody string) string {
	var cands []string
	for _, m := range hrefRe.FindAllStringSubmatch(htmlBody, -1) {
		cands = append(cands, html.UnescapeString(m[1]))
	}
	cands = append(cands, urlRe.FindAllString(text, -1)...)
	for _, c := range cands {
		u, err := url.Parse(strings.TrimSpace(c))
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			continue
		}
		if linkWordRe.MatchString(u.Path + "?" + u.RawQuery) {
			return u.String()
		}
	}
	return ""
}
