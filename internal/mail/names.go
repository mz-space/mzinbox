package mail

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

const (
	consonants = "bcdfghjklmnprstvz"
	vowels     = "aeiou"
	alphabet   = "abcdefghijkmnpqrstuvwxyz23456789" // excludes l/o/0/1 look-alikes
)

// NameRules defines validation and random-generation rules for local parts.
type NameRules struct {
	NameMin     int
	NameMax     int
	RandomStyle string
	RandomLen   int
	BuiltinOff  bool
	Forbidden   []string
}

type nameData struct {
	ViFirst    []string `json:"vi_first"`
	ViLast     []string `json:"vi_last"`
	EnFirst    []string `json:"en_first"`
	EnLast     []string `json:"en_last"`
	Adjectives []string `json:"adjectives"`
	Nouns      []string `json:"nouns"`
}

var names = func() nameData {
	var d nameData
	raw, _ := dataFS.ReadFile("data/names.json")
	_ = json.Unmarshal(raw, &d)
	return d
}()

func randInt(n int) int {
	k, _ := rand.Int(rand.Reader, big.NewInt(int64(n)))
	return int(k.Int64())
}

func pick(set string) byte          { return set[randInt(len(set))] }
func pickWord(list []string) string { return list[randInt(len(list))] }
func digits(n int) string {
	s := ""
	for i := 0; i < n; i++ {
		s += strconv.Itoa(randInt(10))
	}
	return s
}

func humanName() string {
	vi := randInt(2) == 0
	first, last := names.EnFirst, names.EnLast
	if vi {
		first, last = names.ViFirst, names.ViLast
	}
	sep := []string{".", "", "_", "."}[randInt(4)]
	tail := digits(2 + randInt(2))
	if randInt(3) == 0 {
		tail = fmt.Sprintf("%02d", (1980+randInt(30))%100)
	}
	switch randInt(6) {
	case 0, 1:
		return pickWord(first) + sep + pickWord(last) + tail
	case 2:
		return pickWord(last) + sep + pickWord(first) + tail
	case 3:
		return pickWord(names.Adjectives) + pickWord(names.Nouns) + tail
	case 4:
		return pickWord(names.Adjectives) + sep + pickWord(names.Nouns) + tail
	default:
		return pickWord(first) + sep + pickWord(names.Nouns) + tail
	}
}

// RandomName generates a random address local part conforming to rules.
func RandomName(r NameRules) string {
	for i := 0; i < 40; i++ {
		var n string
		switch r.RandomStyle {
		case "chars":
			b := make([]byte, r.RandomLen)
			for j := range b {
				b[j] = pick(alphabet)
			}
			n = string(b)
		case "word":
			b := make([]byte, 0, r.RandomLen)
			for len(b) < r.RandomLen-2 {
				b = append(b, pick(consonants))
				if len(b) < r.RandomLen-2 {
					b = append(b, pick(vowels))
				}
			}
			n = string(append(b, pick("23456789"), pick("0123456789")))
		default:
			n = humanName()
		}
		if CheckName(n, r) == nil {
			return n
		}
	}
	b := make([]byte, 12)
	for j := range b {
		b[j] = pick(alphabet)
	}
	return string(b)
}

// SplitAddress splits "Name", "name@domain", or " NAME@Domain " into lower-case parts.
func SplitAddress(in string) (name, domain string) {
	in = strings.ToLower(strings.TrimSpace(in))
	if i := strings.LastIndexByte(in, '@'); i >= 0 {
		return in[:i], in[i+1:]
	}
	return in, ""
}

// Validation errors returned by CheckName.
var (
	ErrNameLength   = errors.New("length")
	ErrNameChars    = errors.New("chars")
	ErrNameReserved = errors.New("reserved")
)

// NameVerdict explains a name validation decision (used by the admin tester).
type NameVerdict struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"` // length | chars | reserved
	Source string `json:"source,omitempty"` // admin list or built-in category
}

// JudgeName evaluates name against rules and returns a structured verdict.
func JudgeName(name string, r NameRules) NameVerdict {
	switch {
	case len(name) < r.NameMin || len(name) > r.NameMax:
		return NameVerdict{Reason: "length"}
	case !ValidLocal(name) || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") || strings.Contains(name, ".."):
		return NameVerdict{Reason: "chars"}
	case adminBlocked(name, r.Forbidden):
		return NameVerdict{Reason: "reserved", Source: "admin list"}
	}
	if !r.BuiltinOff {
		if cat := builtinBlock.Check(name); cat != "" {
			return NameVerdict{Reason: "reserved", Source: cat}
		}
	}
	return NameVerdict{OK: true}
}

// CheckName validates name against rules.
func CheckName(name string, r NameRules) error {
	switch JudgeName(name, r).Reason {
	case "length":
		return ErrNameLength
	case "chars":
		return ErrNameChars
	case "reserved":
		return ErrNameReserved
	}
	return nil
}

// ValidLocal reports whether l is a valid email local part accepted by MZInbox.
func ValidLocal(l string) bool {
	if l == "" || len(l) > 64 {
		return false
	}
	for _, r := range l {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("._+-", r)) {
			return false
		}
	}
	return true
}
