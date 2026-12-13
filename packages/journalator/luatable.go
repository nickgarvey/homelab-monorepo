package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ParseSavedVariables parses a WoW SavedVariables file: a sequence of
// `Name = value` assignments whose values are Lua literals (nil, booleans,
// numbers, strings and table constructors). It returns the globals by name.
func ParseSavedVariables(src string) (map[string]Value, error) {
	p := &luaParser{src: src}
	globals := map[string]Value{}
	for {
		p.skip()
		if p.pos >= len(p.src) {
			return globals, nil
		}
		name, ok := p.name()
		if !ok {
			return nil, p.errorf("expected a global name")
		}
		p.skip()
		if !p.consume('=') {
			return nil, p.errorf("expected '=' after %s", name)
		}
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		globals[name] = v
		p.skip()
		p.consume(';')
	}
}

// ParseLuaValue parses a single Lua literal.
func ParseLuaValue(src string) (Value, error) {
	p := &luaParser{src: src}
	v, err := p.value()
	if err != nil {
		return nil, err
	}
	p.skip()
	if p.pos != len(p.src) {
		return nil, p.errorf("unexpected text after the value")
	}
	return v, nil
}

type luaParser struct {
	src string
	pos int
}

func (p *luaParser) errorf(format string, args ...any) error {
	line := 1 + strings.Count(p.src[:min(p.pos, len(p.src))], "\n")
	return fmt.Errorf("line %d: %s", line, fmt.Sprintf(format, args...))
}

func (p *luaParser) peek() byte {
	if p.pos < len(p.src) {
		return p.src[p.pos]
	}
	return 0
}

func (p *luaParser) consume(c byte) bool {
	if p.peek() == c {
		p.pos++
		return true
	}
	return false
}

// skip passes whitespace and comments (`-- line` and `--[[ block ]]`).
func (p *luaParser) skip() {
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			p.pos++
		case strings.HasPrefix(p.src[p.pos:], "--"):
			p.pos += 2
			if level, ok := p.longBracket(); ok {
				if _, err := p.longString(level); err != nil {
					p.pos = len(p.src)
				}
				continue
			}
			if i := strings.IndexByte(p.src[p.pos:], '\n'); i >= 0 {
				p.pos += i + 1
			} else {
				p.pos = len(p.src)
			}
		case p.pos == 0 && strings.HasPrefix(p.src, "\xef\xbb\xbf"):
			p.pos += 3
		default:
			return
		}
	}
}

func isNameStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func (p *luaParser) name() (string, bool) {
	start := p.pos
	if !isNameStart(p.peek()) {
		return "", false
	}
	for p.pos < len(p.src) && (isNameStart(p.src[p.pos]) || isDigit(p.src[p.pos])) {
		p.pos++
	}
	return p.src[start:p.pos], true
}

func (p *luaParser) value() (Value, error) {
	p.skip()
	c := p.peek()
	switch {
	case c == '{':
		return p.table()
	case c == '"' || c == '\'':
		return p.quoted()
	case c == '[':
		if level, ok := p.longBracket(); ok {
			return p.longString(level)
		}
	case c == '-':
		p.pos++
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		switch v := v.(type) {
		case int64:
			return -v, nil
		case float64:
			return -v, nil
		}
		return nil, p.errorf("'-' before a value that is not a number")
	case isDigit(c) || c == '.':
		return p.number()
	case isNameStart(c):
		start := p.pos
		n, _ := p.name()
		switch n {
		case "nil":
			return nil, nil
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "math":
			if p.consume('.') {
				if m, _ := p.name(); m == "huge" {
					return math.Inf(1), nil
				}
			}
		}
		p.pos = start
		return nil, p.errorf("unexpected name %q", n)
	}
	if p.pos >= len(p.src) {
		return nil, p.errorf("unexpected end of input")
	}
	return nil, p.errorf("unexpected %q", c)
}

func (p *luaParser) number() (Value, error) {
	start := p.pos
	s := p.src[p.pos:]
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		p.pos += 2
		for p.pos < len(p.src) && strings.IndexByte("0123456789abcdefABCDEF", p.src[p.pos]) >= 0 {
			p.pos++
		}
		u, err := strconv.ParseUint(p.src[start+2:p.pos], 16, 64)
		if err != nil {
			return nil, p.errorf("bad number %q", p.src[start:p.pos])
		}
		if u < 1<<63 {
			return int64(u), nil
		}
		return float64(u), nil
	}
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if isDigit(c) || c == '.' {
			p.pos++
		} else if (c == 'e' || c == 'E') && p.pos+1 < len(p.src) {
			p.pos++
			if p.src[p.pos] == '+' || p.src[p.pos] == '-' {
				p.pos++
			}
		} else {
			break
		}
	}
	text := p.src[start:p.pos]
	if !strings.ContainsAny(text, ".eE") {
		if i, err := strconv.ParseInt(text, 10, 64); err == nil {
			return i, nil
		}
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return nil, p.errorf("bad number %q", text)
	}
	if f == math.Trunc(f) && math.Abs(f) < 1<<53 {
		return int64(f), nil
	}
	return f, nil
}

func (p *luaParser) quoted() (Value, error) {
	q := p.src[p.pos]
	p.pos++
	var b strings.Builder
	for {
		if p.pos >= len(p.src) {
			return nil, p.errorf("unfinished string")
		}
		c := p.src[p.pos]
		p.pos++
		switch c {
		case q:
			return b.String(), nil
		case '\n':
			return nil, p.errorf("newline in a string")
		case '\\':
			if p.pos >= len(p.src) {
				return nil, p.errorf("unfinished string")
			}
			e := p.src[p.pos]
			p.pos++
			switch e {
			case 'a':
				b.WriteByte('\a')
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'n', '\n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'v':
				b.WriteByte('\v')
			case 'x':
				if p.pos+2 > len(p.src) {
					return nil, p.errorf("bad \\x escape")
				}
				n, err := strconv.ParseUint(p.src[p.pos:p.pos+2], 16, 8)
				if err != nil {
					return nil, p.errorf("bad \\x escape")
				}
				b.WriteByte(byte(n))
				p.pos += 2
			case 'z':
				for p.pos < len(p.src) && strings.IndexByte(" \t\r\n\f\v", p.src[p.pos]) >= 0 {
					p.pos++
				}
			case '\r':
				b.WriteByte('\n')
				p.consume('\n')
			default:
				if isDigit(e) {
					n := int(e - '0')
					for i := 0; i < 2 && isDigit(p.peek()); i++ {
						n = n*10 + int(p.src[p.pos]-'0')
						p.pos++
					}
					if n > 255 {
						return nil, p.errorf("escape \\%d is too large", n)
					}
					b.WriteByte(byte(n))
				} else {
					// \\, \", \' and any other character stand for themselves.
					b.WriteByte(e)
				}
			}
		default:
			b.WriteByte(c)
		}
	}
}

// longBracket reads `[[` or `[==[` at the cursor and returns its level. On
// no match the cursor does not move.
func (p *luaParser) longBracket() (int, bool) {
	s := p.src[p.pos:]
	if !strings.HasPrefix(s, "[") {
		return 0, false
	}
	level := 0
	for level+1 < len(s) && s[level+1] == '=' {
		level++
	}
	if level+1 < len(s) && s[level+1] == '[' {
		p.pos += level + 2
		return level, true
	}
	return 0, false
}

func (p *luaParser) longString(level int) (Value, error) {
	closing := "]" + strings.Repeat("=", level) + "]"
	i := strings.Index(p.src[p.pos:], closing)
	if i < 0 {
		return nil, p.errorf("unfinished long string")
	}
	s := p.src[p.pos : p.pos+i]
	p.pos += i + len(closing)
	// A newline right after the opening bracket is not part of the string.
	if strings.HasPrefix(s, "\r\n") {
		s = s[2:]
	} else if strings.HasPrefix(s, "\n") {
		s = s[1:]
	}
	return s, nil
}

// table parses a table constructor. Positional fields take the keys 1, 2,
// ... in order, as in Lua.
func (p *luaParser) table() (Value, error) {
	p.pos++ // {
	t := NewTable()
	next := int64(1)
	for {
		p.skip()
		if p.consume('}') {
			return t, nil
		}
		var key, val Value
		var err error
		switch {
		case p.peek() == '[' && !strings.HasPrefix(p.src[p.pos:], "[[") && !strings.HasPrefix(p.src[p.pos:], "[="):
			p.pos++
			if key, err = p.value(); err != nil {
				return nil, err
			}
			p.skip()
			if !p.consume(']') {
				return nil, p.errorf("expected ']'")
			}
			p.skip()
			if !p.consume('=') {
				return nil, p.errorf("expected '=' after a [key]")
			}
			if val, err = p.value(); err != nil {
				return nil, err
			}
		default:
			start := p.pos
			if n, ok := p.name(); ok && n != "nil" && n != "true" && n != "false" && n != "math" {
				p.skip()
				if p.consume('=') {
					key = n
					if val, err = p.value(); err != nil {
						return nil, err
					}
					break
				}
			}
			p.pos = start
			if val, err = p.value(); err != nil {
				return nil, err
			}
			key = next
			next++
		}
		if err := t.Set(key, val); err != nil {
			return nil, p.errorf("%v", err)
		}
		p.skip()
		if !p.consume(',') && !p.consume(';') {
			p.skip()
			if !p.consume('}') {
				return nil, p.errorf("expected ',' or '}' in a table")
			}
			return t, nil
		}
	}
}
