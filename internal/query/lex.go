// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package query

import (
	"fmt"
	"strconv"
)

// ItemType enumerates token kinds.
type ItemType int

const (
	ItemEOF ItemType = iota
	ItemIdent
	ItemNumber
	ItemString
	ItemLeftBrace
	ItemRightBrace
	ItemLeftParen
	ItemRightParen
	ItemLeftBracket
	ItemRightBracket
	ItemComma
	ItemAssign
	ItemNEQ
	ItemRe
	ItemNotRe
	ItemAdd
	ItemSub
	ItemMul
	ItemDiv
	ItemMod
	ItemPow
	ItemEQL
	ItemGTR
	ItemLSS
	ItemGTE
	ItemLTE
)

// Token is a lexical token.
type Token struct {
	Typ ItemType
	Val string
	Pos int
}

func isIdentStart(c byte) bool {
	return c == '_' || c == ':' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isIdentChar(c byte) bool { return isIdentStart(c) || c >= '0' && c <= '9' }
func isDigit(c byte) bool     { return c >= '0' && c <= '9' }

// Lex tokenizes a PromQL expression.
func Lex(input string) ([]Token, error) {
	var toks []Token
	i := 0
	for i < len(input) {
		c := input[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case isIdentStart(c):
			j := i + 1
			for j < len(input) && isIdentChar(input[j]) {
				j++
			}
			toks = append(toks, Token{ItemIdent, input[i:j], i})
			i = j
		case isDigit(c) || c == '.' && i+1 < len(input) && isDigit(input[i+1]):
			j := i
			for j < len(input) && isDigit(input[j]) {
				j++
			}
			if j < len(input) && input[j] == '.' {
				j++
				for j < len(input) && isDigit(input[j]) {
					j++
				}
			}
			if j < len(input) && (input[j] == 'e' || input[j] == 'E') {
				k := j + 1
				if k < len(input) && (input[k] == '+' || input[k] == '-') {
					k++
				}
				if k < len(input) && isDigit(input[k]) {
					for k < len(input) && isDigit(input[k]) {
						k++
					}
					j = k
				}
			}
			toks = append(toks, Token{ItemNumber, input[i:j], i})
			i = j
		case c == '"' || c == '\'':
			s, j, err := scanString(input, i)
			if err != nil {
				return nil, err
			}
			toks = append(toks, Token{ItemString, s, i})
			i = j
		case c == '=':
			if i+1 < len(input) && input[i+1] == '~' {
				toks = append(toks, Token{ItemRe, "=~", i})
				i += 2
			} else if i+1 < len(input) && input[i+1] == '=' {
				toks = append(toks, Token{ItemEQL, "==", i})
				i += 2
			} else {
				toks = append(toks, Token{ItemAssign, "=", i})
				i++
			}
		case c == '!':
			if i+1 >= len(input) {
				return nil, fmt.Errorf("query: dangling '!' at %d", i)
			}
			switch input[i+1] {
			case '=':
				toks = append(toks, Token{ItemNEQ, "!=", i})
			case '~':
				toks = append(toks, Token{ItemNotRe, "!~", i})
			default:
				return nil, fmt.Errorf("query: unexpected '!' at %d", i)
			}
			i += 2
		case c == '>':
			if i+1 < len(input) && input[i+1] == '=' {
				toks = append(toks, Token{ItemGTE, ">=", i})
				i += 2
			} else {
				toks = append(toks, Token{ItemGTR, ">", i})
				i++
			}
		case c == '<':
			if i+1 < len(input) && input[i+1] == '=' {
				toks = append(toks, Token{ItemLTE, "<=", i})
				i += 2
			} else {
				toks = append(toks, Token{ItemLSS, "<", i})
				i++
			}
		case c == '+':
			toks = append(toks, Token{ItemAdd, "+", i})
			i++
		case c == '-':
			toks = append(toks, Token{ItemSub, "-", i})
			i++
		case c == '*':
			toks = append(toks, Token{ItemMul, "*", i})
			i++
		case c == '/':
			toks = append(toks, Token{ItemDiv, "/", i})
			i++
		case c == '%':
			toks = append(toks, Token{ItemMod, "%", i})
			i++
		case c == '^':
			toks = append(toks, Token{ItemPow, "^", i})
			i++
		case c == '{':
			toks = append(toks, Token{ItemLeftBrace, "{", i})
			i++
		case c == '}':
			toks = append(toks, Token{ItemRightBrace, "}", i})
			i++
		case c == '(':
			toks = append(toks, Token{ItemLeftParen, "(", i})
			i++
		case c == ')':
			toks = append(toks, Token{ItemRightParen, ")", i})
			i++
		case c == '[':
			toks = append(toks, Token{ItemLeftBracket, "[", i})
			i++
		case c == ']':
			toks = append(toks, Token{ItemRightBracket, "]", i})
			i++
		case c == ',':
			toks = append(toks, Token{ItemComma, ",", i})
			i++
		default:
			return nil, fmt.Errorf("query: unexpected character %q at %d", c, i)
		}
	}
	toks = append(toks, Token{ItemEOF, "", len(input)})
	return toks, nil
}

func scanString(input string, i int) (string, int, error) {
	quote := input[i]
	j := i + 1
	var out []byte
	for j < len(input) {
		c := input[j]
		if c == quote {
			return string(out), j + 1, nil
		}
		if c == '\\' {
			j++
			if j >= len(input) {
				break
			}
			switch input[j] {
			case 'n':
				out = append(out, '\n')
			case 't':
				out = append(out, '\t')
			case '\\':
				out = append(out, '\\')
			case '"':
				out = append(out, '"')
			case '\'':
				out = append(out, '\'')
			default:
				return "", 0, fmt.Errorf("query: unknown escape \\%c at %d", input[j], j)
			}
			j++
			continue
		}
		out = append(out, c)
		j++
	}
	return "", 0, fmt.Errorf("query: unterminated string at %d", i)
}

func parseNumber(s string) (float64, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, fmt.Errorf("query: invalid number %q", s)
	}
	return v, nil
}
