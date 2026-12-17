package mail

import (
	"embed"
	"encoding/json"
	"regexp"
	"strings"
)

//go:embed data/*.json
var dataFS embed.FS

type blockGroup struct {
	Match string   `json:"match"` // exact | contains
	Words []string `json:"words"`
}

type blocklist struct {
	exact    map[string]string // normalized word -> category
	contains [][2]string       // {normalized word, category}
}

var builtinBlock = loadBlocklist()

func loadBlocklist() *blocklist {
	raw, _ := dataFS.ReadFile("data/blocklist.json")
	var groups map[string]json.RawMessage
	_ = json.Unmarshal(raw, &groups)
	bl := &blocklist{exact: map[string]string{}}
	for name, msg := range groups {
		var g blockGroup
		if strings.HasPrefix(name, "_") || json.Unmarshal(msg, &g) != nil {
			continue
		}
		cat := strings.TrimSuffix(name, "_short")
		for _, w := range g.Words {
			n := normalizeName(w)
			if n == "" {
				continue
			}
			if g.Match == "contains" {
				bl.contains = append(bl.contains, [2]string{n, cat})
			} else {
				bl.exact[n] = cat
			}
		}
	}
	return bl
}

var leet = strings.NewReplacer("0", "o", "1", "i", "3", "e", "4", "a", "5", "s", "7", "t", "8", "b", "@", "a", "$", "s",
	".", "", "_", "", "-", "", "+", "")

var edgeDigits = regexp.MustCompile(`^[0-9]+|[0-9]+$`)

func normalizeName(s string) string {
	s = strings.NewReplacer(".", "", "_", "", "-", "", "+", "").Replace(strings.ToLower(strings.TrimSpace(s)))
	if core := edgeDigits.ReplaceAllString(s, ""); core != "" {
		s = core
	}
	return leet.Replace(s)
}

func forms(name string) []string {
	full := leet.Replace(strings.ToLower(strings.TrimSpace(name)))
	return []string{normalizeName(name), full}
}

// Check returns the category that blocks name, or "" when allowed.
func (b *blocklist) Check(name string) string {
	for _, n := range forms(name) {
		if cat, ok := b.exact[n]; ok {
			return cat
		}
		for _, c := range b.contains {
			if strings.Contains(n, c[0]) {
				return c[1]
			}
		}
	}
	return ""
}

func adminBlocked(name string, list []string) bool {
	for _, n := range forms(name) {
		if adminMatch(n, list) {
			return true
		}
	}
	return false
}

func adminMatch(n string, list []string) bool {
	for _, e := range list {
		if !strings.Contains(e, "*") {
			if normalizeName(e) == n {
				return true
			}
			continue
		}
		parts := strings.Split(strings.ToLower(e), "*")
		for i, p := range parts {
			parts[i] = regexp.QuoteMeta(leet.Replace(p))
		}
		if re, err := regexp.Compile("^" + strings.Join(parts, ".*") + "$"); err == nil && re.MatchString(n) {
			return true
		}
	}
	return false
}
