package entity

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/fastygo/server/pkg/domain"
)

// MaxSafeInt is the maximum lossless integer in Entity v3 portable JSON (2^53 - 1).
const MaxSafeInt int64 = (1 << 53) - 1

// MinSafeInt is the minimum lossless integer in Entity v3 portable JSON (-(2^53 - 1)).
const MinSafeInt int64 = -MaxSafeInt

// ParsePortableJSON parses raw UTF-8 JSON bytes enforcing the Entity v3 portable subset:
// no duplicate object keys (even after Unicode escape decoding), no negative zero (-0),
// no floats/exponents, integers within [MinSafeInt, MaxSafeInt], no unpaired UTF-16
// surrogates, and no trailing tokens.
func ParsePortableJSON(raw []byte) (any, error) {
	if !utf8.Valid(raw) {
		return nil, invalid("invalid UTF-8")
	}
	p := &portableParser{src: string(raw)}
	p.skipWS()
	val, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.pos != len(p.src) {
		return nil, invalid("trailing JSON data at byte %d", p.pos)
	}
	return val, nil
}

// maxPortableDepth matches the nesting limit of encoding/json and prevents
// deeply nested or cyclic input from overflowing the stack.
const maxPortableDepth = domain.MaxNestingDepth

// CheckPortable verifies that an already-decoded Go value belongs to the Entity v3 portable subset.
func CheckPortable(v any) error {
	return checkPortable(v, 0)
}

func checkPortable(v any, depth int) error {
	switch v.(type) {
	case []any, map[string]any:
		if depth >= maxPortableDepth {
			return invalid("portable JSON nesting exceeds %d", maxPortableDepth)
		}
	}
	switch x := v.(type) {
	case nil, bool:
		return nil
	case string:
		if !utf8.ValidString(x) {
			return invalid("invalid UTF-8 string")
		}
		return nil
	case int:
		return checkSafeInt(int64(x))
	case int8:
		return checkSafeInt(int64(x))
	case int16:
		return checkSafeInt(int64(x))
	case int32:
		return checkSafeInt(int64(x))
	case int64:
		return checkSafeInt(x)
	case uint:
		if uint64(x) > uint64(MaxSafeInt) {
			return invalid("integer outside safe JSON range")
		}
		return nil
	case uint8, uint16, uint32:
		return nil
	case uint64:
		if x > uint64(MaxSafeInt) {
			return invalid("integer outside safe JSON range")
		}
		return nil
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Trunc(x) != x || x < float64(MinSafeInt) || x > float64(MaxSafeInt) {
			return invalid("expected safe JSON integer literal")
		}
		return nil
	case json.Number:
		s := x.String()
		if s == "-0" || strings.ContainsAny(s, ".eE") {
			return invalid("expected safe JSON integer literal")
		}
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return invalid("expected safe JSON integer literal")
		}
		return checkSafeInt(n)
	case []any:
		for _, item := range x {
			if err := checkPortable(item, depth+1); err != nil {
				return err
			}
		}
		return nil
	case []string:
		for _, item := range x {
			if !utf8.ValidString(item) {
				return invalid("invalid UTF-8 string")
			}
		}
		return nil
	case map[string]any:
		for k, val := range x {
			if !utf8.ValidString(k) {
				return invalid("invalid UTF-8 key")
			}
			if err := checkPortable(val, depth+1); err != nil {
				return err
			}
		}
		return nil
	default:
		return invalid("unsupported portable value type %T", v)
	}
}

func checkSafeInt(n int64) error {
	if n < MinSafeInt || n > MaxSafeInt {
		return invalid("integer %d outside safe JSON range", n)
	}
	return nil
}

type portableParser struct {
	src   string
	pos   int
	depth int
}

func (p *portableParser) skipWS() {
	for p.pos < len(p.src) {
		switch p.src[p.pos] {
		case ' ', '\t', '\r', '\n':
			p.pos++
		default:
			return
		}
	}
}

func (p *portableParser) parseValue() (any, error) {
	p.skipWS()
	if p.pos >= len(p.src) {
		return nil, invalid("unexpected end of JSON")
	}
	switch p.src[p.pos] {
	case '{', '[':
		if p.depth >= maxPortableDepth {
			return nil, invalid("portable JSON nesting exceeds %d", maxPortableDepth)
		}
		isObject := p.src[p.pos] == '{'
		p.depth++
		var v any
		var err error
		if isObject {
			v, err = p.parseObject()
		} else {
			v, err = p.parseArray()
		}
		p.depth--
		return v, err
	case '"':
		return p.parseString()
	case 't':
		if strings.HasPrefix(p.src[p.pos:], "true") {
			p.pos += 4
			return true, nil
		}
		return nil, invalid("invalid literal at byte %d", p.pos)
	case 'f':
		if strings.HasPrefix(p.src[p.pos:], "false") {
			p.pos += 5
			return false, nil
		}
		return nil, invalid("invalid literal at byte %d", p.pos)
	case 'n':
		if strings.HasPrefix(p.src[p.pos:], "null") {
			p.pos += 4
			return nil, nil
		}
		return nil, invalid("invalid literal at byte %d", p.pos)
	default:
		if p.src[p.pos] == '-' || (p.src[p.pos] >= '0' && p.src[p.pos] <= '9') {
			return p.parseInteger()
		}
		return nil, invalid("unexpected token %q at byte %d", p.src[p.pos], p.pos)
	}
}

func (p *portableParser) parseObject() (map[string]any, error) {
	p.pos++ // skip '{'
	out := map[string]any{}
	p.skipWS()
	if p.pos < len(p.src) && p.src[p.pos] == '}' {
		p.pos++
		return out, nil
	}
	for {
		p.skipWS()
		if p.pos >= len(p.src) || p.src[p.pos] != '"' {
			return nil, invalid("expected object key string at byte %d", p.pos)
		}
		key, err := p.parseString()
		if err != nil {
			return nil, err
		}
		if _, dup := out[key]; dup {
			return nil, invalid("duplicate key: %s", key)
		}
		p.skipWS()
		if p.pos >= len(p.src) || p.src[p.pos] != ':' {
			return nil, invalid("expected ':' after key %q", key)
		}
		p.pos++
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		out[key] = val
		p.skipWS()
		if p.pos >= len(p.src) {
			return nil, invalid("unterminated object")
		}
		if p.src[p.pos] == '}' {
			p.pos++
			return out, nil
		}
		if p.src[p.pos] != ',' {
			return nil, invalid("expected ',' or '}' at byte %d", p.pos)
		}
		p.pos++
	}
}

func (p *portableParser) parseArray() ([]any, error) {
	p.pos++ // skip '['
	out := []any{}
	p.skipWS()
	if p.pos < len(p.src) && p.src[p.pos] == ']' {
		p.pos++
		return out, nil
	}
	for {
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		out = append(out, val)
		p.skipWS()
		if p.pos >= len(p.src) {
			return nil, invalid("unterminated array")
		}
		if p.src[p.pos] == ']' {
			p.pos++
			return out, nil
		}
		if p.src[p.pos] != ',' {
			return nil, invalid("expected ',' or ']' at byte %d", p.pos)
		}
		p.pos++
	}
}

func (p *portableParser) parseString() (string, error) {
	p.pos++ // skip '"'
	var b strings.Builder
	for p.pos < len(p.src) {
		ch := p.src[p.pos]
		if ch == '"' {
			p.pos++
			return b.String(), nil
		}
		if ch < 0x20 {
			return "", invalid("unescaped control character in string")
		}
		if ch == '\\' {
			p.pos++
			if p.pos >= len(p.src) {
				return "", invalid("unterminated escape sequence")
			}
			esc := p.src[p.pos]
			p.pos++
			switch esc {
			case '"', '\\', '/':
				b.WriteByte(esc)
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'u':
				u1, err := p.parseHex4()
				if err != nil {
					return "", err
				}
				if u1 >= 0xD800 && u1 <= 0xDBFF {
					if !strings.HasPrefix(p.src[p.pos:], "\\u") {
						return "", invalid("unpaired Unicode high surrogate")
					}
					p.pos += 2
					u2, err := p.parseHex4()
					if err != nil {
						return "", err
					}
					if u2 < 0xDC00 || u2 > 0xDFFF {
						return "", invalid("invalid Unicode low surrogate")
					}
					b.WriteRune(utf16.DecodeRune(rune(u1), rune(u2)))
				} else if u1 >= 0xDC00 && u1 <= 0xDFFF {
					return "", invalid("unpaired Unicode low surrogate")
				} else {
					b.WriteRune(rune(u1))
				}
			default:
				return "", invalid("invalid escape sequence \\%c", esc)
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(p.src[p.pos:])
		if r == utf8.RuneError && size == 1 {
			return "", invalid("invalid UTF-8 in string")
		}
		b.WriteRune(r)
		p.pos += size
	}
	return "", invalid("unterminated string")
}

func (p *portableParser) parseHex4() (uint16, error) {
	if p.pos+4 > len(p.src) {
		return 0, invalid("truncated \\u escape")
	}
	v, err := strconv.ParseUint(p.src[p.pos:p.pos+4], 16, 16)
	if err != nil {
		return 0, invalid("invalid \\u escape: %v", err)
	}
	p.pos += 4
	return uint16(v), nil
}

func (p *portableParser) parseInteger() (int64, error) {
	start := p.pos
	if p.src[p.pos] == '-' {
		p.pos++
		if p.pos >= len(p.src) {
			return 0, invalid("invalid number")
		}
	}
	if p.src[p.pos] == '0' {
		p.pos++
		if p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
			return 0, invalid("leading zero in number")
		}
	} else if p.src[p.pos] >= '1' && p.src[p.pos] <= '9' {
		for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
			p.pos++
		}
	} else {
		return 0, invalid("invalid number")
	}
	if p.pos < len(p.src) && (p.src[p.pos] == '.' || p.src[p.pos] == 'e' || p.src[p.pos] == 'E') {
		return 0, invalid("expected safe JSON integer literal")
	}
	raw := p.src[start:p.pos]
	if raw == "-0" {
		return 0, invalid("negative zero")
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, invalid("integer outside safe JSON range")
	}
	if err := checkSafeInt(n); err != nil {
		return 0, err
	}
	return n, nil
}

// toSafeInt64 converts an integer-like Go value to int64 within [MinSafeInt, MaxSafeInt].
func toSafeInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		i := int64(n)
		return i, i >= MinSafeInt && i <= MaxSafeInt
	case int8:
		return int64(n), true
	case int16:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, n >= MinSafeInt && n <= MaxSafeInt
	case uint:
		if uint64(n) > uint64(MaxSafeInt) {
			return 0, false
		}
		return int64(n), true
	case uint8:
		return int64(n), true
	case uint16:
		return int64(n), true
	case uint32:
		return int64(n), true
	case uint64:
		if n > uint64(MaxSafeInt) {
			return 0, false
		}
		return int64(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n < float64(MinSafeInt) || n > float64(MaxSafeInt) {
			return 0, false
		}
		return int64(n), true
	case json.Number:
		s := n.String()
		if s == "-0" || strings.ContainsAny(s, ".eE") {
			return 0, false
		}
		i, err := strconv.ParseInt(s, 10, 64)
		if err != nil || i < MinSafeInt || i > MaxSafeInt {
			return 0, false
		}
		return i, true
	default:
		return 0, false
	}
}

func deepCopyPortable(v any) (any, error) {
	return deepCopyPortableDepth(v, 0)
}

func deepCopyPortableDepth(v any, depth int) (any, error) {
	switch v.(type) {
	case map[string]any, []any:
		if depth >= maxPortableDepth {
			return nil, invalid("portable JSON nesting exceeds %d", maxPortableDepth)
		}
	}
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			cp, err := deepCopyPortableDepth(val, depth+1)
			if err != nil {
				return nil, err
			}
			out[k] = cp
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			cp, err := deepCopyPortableDepth(val, depth+1)
			if err != nil {
				return nil, err
			}
			out[i] = cp
		}
		return out, nil
	default:
		return v, nil
	}
}

func portableEqual(a, b any, depth int) (bool, error) {
	if a == nil && b == nil {
		return true, nil
	}
	if a == nil || b == nil {
		return false, nil
	}
	switch av := a.(type) {
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv, nil
	case string:
		bv, ok := b.(string)
		return ok && av == bv, nil
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false, nil
		}
		if depth >= maxPortableDepth {
			return false, invalid("portable JSON nesting exceeds %d", maxPortableDepth)
		}
		for i := range av {
			eq, err := portableEqual(av[i], bv[i], depth+1)
			if err != nil || !eq {
				return false, err
			}
		}
		return true, nil
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false, nil
		}
		if depth >= maxPortableDepth {
			return false, invalid("portable JSON nesting exceeds %d", maxPortableDepth)
		}
		for k, v := range av {
			other, exists := bv[k]
			if !exists {
				return false, nil
			}
			eq, err := portableEqual(v, other, depth+1)
			if err != nil || !eq {
				return false, err
			}
		}
		return true, nil
	default:
		ai, aok := toSafeInt64(a)
		bi, bok := toSafeInt64(b)
		if aok && bok {
			return ai == bi, nil
		}
		if err := domain.CheckDataDepth(a); err != nil {
			return false, err
		}
		if err := domain.CheckDataDepth(b); err != nil {
			return false, err
		}
		return fmt.Sprintf("%T:%v", a, a) == fmt.Sprintf("%T:%v", b, b), nil
	}
}
