// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

package query

import (
	"fmt"
	"time"

	"github.com/swe-kristian/chronodb/internal/index"
)

const (
	precCmp = 1
	precAdd = 2
	precMul = 3
	precPow = 4
)

func binaryPrec(t ItemType) int {
	switch t {
	case ItemEQL, ItemNEQ, ItemGTR, ItemLSS, ItemGTE, ItemLTE:
		return precCmp
	case ItemAdd, ItemSub:
		return precAdd
	case ItemMul, ItemDiv, ItemMod:
		return precMul
	case ItemPow:
		return precPow
	}
	return 0
}

func isComparison(t ItemType) bool { return binaryPrec(t) == precCmp }

var aggregations = map[string]bool{"sum": true, "avg": true, "min": true, "max": true, "count": true}

type parser struct {
	toks []Token
	pos  int
}

// Parse compiles an expression into an AST.
func Parse(input string) (Node, error) {
	toks, err := Lex(input)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	n, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if p.peek().Typ != ItemEOF {
		return nil, p.errorf("unexpected %q", p.peek().Val)
	}
	return n, nil
}

func (p *parser) peek() Token { return p.toks[p.pos] }

func (p *parser) next() Token {
	t := p.toks[p.pos]
	if t.Typ != ItemEOF {
		p.pos++
	}
	return t
}

func (p *parser) errorf(format string, args ...any) error {
	return fmt.Errorf("parse error at %d: %s", p.peek().Pos, fmt.Sprintf(format, args...))
}

func (p *parser) expect(t ItemType, what string) error {
	got := p.next()
	if got.Typ != t {
		return p.errorf("expected %s, got %q", what, got.Val)
	}
	return nil
}

func (p *parser) parseExpr() (Node, error) { return p.parseBinary(precCmp) }

func (p *parser) parseBinary(minPrec int) (Node, error) {
	lhs, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		tok := p.peek()
		if tok.Typ == ItemIdent {
			switch tok.Val {
			case "and", "or", "unless":
				return nil, p.errorf("operator %q is not supported by chronodb", tok.Val)
			}
		}
		prec := binaryPrec(tok.Typ)
		if prec == 0 || prec < minPrec {
			return lhs, nil
		}
		p.next()
		be := &BinaryExpr{Op: tok.Typ, LHS: lhs}
		if isComparison(tok.Typ) {
			if p.peek().Typ == ItemIdent && p.peek().Val == "bool" {
				p.next()
				be.ReturnBool = true
			}
		}
		be.Matching, err = p.parseVectorMatching()
		if err != nil {
			return nil, err
		}
		next := prec + 1
		if tok.Typ == ItemPow {
			next = prec
		}
		rhs, err := p.parseBinary(next)
		if err != nil {
			return nil, err
		}
		be.RHS = rhs
		lhs = be
	}
}

func (p *parser) parseVectorMatching() (*VectorMatching, error) {
	t := p.peek()
	if t.Typ != ItemIdent {
		return nil, nil
	}
	switch t.Val {
	case "on", "ignoring":
		p.next()
		l, err := p.parseLabelList()
		if err != nil {
			return nil, err
		}
		vm := &VectorMatching{On: t.Val == "on", MatchingLabels: l}
		if err := p.parseGroupModifier(vm); err != nil {
			return nil, err
		}
		return vm, nil
	case "group_left", "group_right":
		vm := &VectorMatching{}
		if err := p.parseGroupModifier(vm); err != nil {
			return nil, err
		}
		return vm, nil
	}
	return nil, nil
}

func (p *parser) parseGroupModifier(vm *VectorMatching) error {
	t := p.peek()
	if t.Typ != ItemIdent || t.Val != "group_left" && t.Val != "group_right" {
		return nil
	}
	p.next()
	vm.Card = CardManyToOne
	if t.Val == "group_right" {
		vm.Card = CardOneToMany
	}
	if p.peek().Typ == ItemLeftParen {
		l, err := p.parseLabelList()
		if err != nil {
			return err
		}
		vm.Include = l
	}
	return nil
}

func (p *parser) parseLabelList() ([]string, error) {
	if err := p.expect(ItemLeftParen, "'('"); err != nil {
		return nil, err
	}
	var out []string
	for p.peek().Typ != ItemRightParen {
		if p.peek().Typ == ItemEOF {
			return nil, p.errorf("unterminated label list")
		}
		t := p.next()
		if t.Typ != ItemIdent && t.Typ != ItemString {
			return nil, p.errorf("expected label name, got %q", t.Val)
		}
		out = append(out, t.Val)
		if p.peek().Typ == ItemComma {
			p.next()
		}
	}
	p.next()
	return out, nil
}

func (p *parser) parseUnary() (Node, error) {
	t := p.peek()
	if t.Typ == ItemSub || t.Typ == ItemAdd {
		p.next()
		inner, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return &UnaryExpr{Op: t.Typ, Expr: inner}, nil
	}
	return p.parsePrimary()
}

func (p *parser) parsePrimary() (Node, error) {
	t := p.next()
	switch t.Typ {
	case ItemNumber:
		v, err := parseNumber(t.Val)
		if err != nil {
			return nil, err
		}
		return &NumberLiteral{Val: v}, nil
	case ItemLeftParen:
		e, err := p.parseExpr()
		if err != nil {
			return nil, err
		}
		if err := p.expect(ItemRightParen, "')'"); err != nil {
			return nil, err
		}
		return e, nil
	case ItemLeftBrace:
		p.pos--
		return p.parseSelector("")
	case ItemIdent:
		switch t.Val {
		case "and", "or", "unless":
			return nil, p.errorf("operator %q is not supported by chronodb", t.Val)
		case "offset", "at":
			return nil, p.errorf("%q is not supported by chronodb", t.Val)
		}
		if aggregations[t.Val] {
			return p.parseAggregation(t.Val)
		}
		if p.peek().Typ == ItemLeftParen {
			if !isFunction(t.Val) {
				return nil, p.errorf("unknown function %q", t.Val)
			}
			return p.parseCall(t.Val)
		}
		return p.parseSelector(t.Val)
	case ItemString:
		return nil, p.errorf("string literals are only valid as matcher values")
	}
	return nil, p.errorf("unexpected token %q", t.Val)
}

func (p *parser) parseAggregation(op string) (Node, error) {
	ae := &AggregateExpr{Op: op}
	if p.peek().Typ == ItemIdent && (p.peek().Val == "by" || p.peek().Val == "without") {
		ae.Without = p.next().Val == "without"
		l, err := p.parseLabelList()
		if err != nil {
			return nil, err
		}
		ae.Grouping = l
	}
	if err := p.expect(ItemLeftParen, "'(' after "+op); err != nil {
		return nil, err
	}
	e, err := p.parseExpr()
	if err != nil {
		return nil, err
	}
	if err := p.expect(ItemRightParen, "')'"); err != nil {
		return nil, err
	}
	ae.Expr = e
	// PromQL also allows the grouping modifier after the expression:
	// sum(rate(x[5m])) by (job).
	if p.peek().Typ == ItemIdent && (p.peek().Val == "by" || p.peek().Val == "without") {
		if ae.Grouping != nil || ae.Without {
			return nil, p.errorf("duplicate grouping modifier for %s", op)
		}
		ae.Without = p.next().Val == "without"
		l, err := p.parseLabelList()
		if err != nil {
			return nil, err
		}
		ae.Grouping = l
	}
	return ae, nil
}

func (p *parser) parseCall(fn string) (Node, error) {
	if err := p.expect(ItemLeftParen, "'('"); err != nil {
		return nil, err
	}
	var args []Node
	if p.peek().Typ != ItemRightParen {
		for {
			arg, err := p.parseExpr()
			if err != nil {
				return nil, err
			}
			args = append(args, arg)
			if p.peek().Typ == ItemComma {
				p.next()
				continue
			}
			break
		}
	}
	if err := p.expect(ItemRightParen, "')'"); err != nil {
		return nil, err
	}
	if err := validateCall(fn, args); err != nil {
		return nil, err
	}
	return &Call{Func: fn, Args: args}, nil
}

// validateCall rejects argument shapes that cannot be evaluated. rate,
// irate, and increase need a range selector; topk, bottomk, and
// histogram_quantile need a scalar first argument.
func validateCall(fn string, args []Node) error {
	switch fn {
	case "rate", "irate", "increase":
		if len(args) != 1 {
			return fmt.Errorf("query: %s() takes one argument", fn)
		}
		vs, ok := args[0].(*VectorSelector)
		if !ok || vs.Range <= 0 {
			return fmt.Errorf("query: %s() requires a range vector, for example %s(metric[5m])", fn, fn)
		}
	case "topk", "bottomk":
		if len(args) != 2 {
			return fmt.Errorf("query: %s() takes two arguments", fn)
		}
		if _, ok := args[0].(*NumberLiteral); !ok {
			return fmt.Errorf("query: %s() requires a scalar first argument", fn)
		}
	case "histogram_quantile":
		if len(args) != 2 {
			return fmt.Errorf("query: histogram_quantile() takes two arguments")
		}
		if _, ok := args[0].(*NumberLiteral); !ok {
			return fmt.Errorf("query: histogram_quantile() requires a scalar first argument")
		}
	}
	return nil
}

func (p *parser) parseSelector(name string) (Node, error) {
	vs := &VectorSelector{Name: name}
	if p.peek().Typ == ItemLeftBrace {
		p.next()
		for p.peek().Typ != ItemRightBrace {
			if p.peek().Typ == ItemEOF {
				return nil, p.errorf("unterminated label matchers")
			}
			nameTok := p.next()
			if nameTok.Typ != ItemIdent && nameTok.Typ != ItemString {
				return nil, p.errorf("expected label name, got %q", nameTok.Val)
			}
			var mt index.MatchType
			switch op := p.next(); op.Typ {
			case ItemAssign:
				mt = index.MatchEqual
			case ItemNEQ:
				mt = index.MatchNotEqual
			case ItemRe:
				mt = index.MatchRegexp
			case ItemNotRe:
				mt = index.MatchNotRegexp
			default:
				return nil, p.errorf("expected matcher operator, got %q", op.Val)
			}
			valTok := p.next()
			if valTok.Typ != ItemString {
				return nil, p.errorf("expected quoted matcher value, got %q", valTok.Val)
			}
			m, err := index.NewMatcher(mt, nameTok.Val, valTok.Val)
			if err != nil {
				return nil, err
			}
			vs.Matchers = append(vs.Matchers, *m)
			if p.peek().Typ == ItemComma {
				p.next()
			}
		}
		p.next()
	}
	if p.peek().Typ == ItemLeftBracket {
		p.next()
		d, err := p.parseDuration()
		if err != nil {
			return nil, err
		}
		vs.Range = d
		if err := p.expect(ItemRightBracket, "']'"); err != nil {
			return nil, err
		}
	}
	return vs, nil
}

func (p *parser) parseDuration() (time.Duration, error) {
	nt := p.next()
	if nt.Typ != ItemNumber {
		return 0, p.errorf("expected a number in range selector, got %q", nt.Val)
	}
	ut := p.next()
	if ut.Typ != ItemIdent {
		return 0, p.errorf("expected a duration unit, got %q", ut.Val)
	}
	v, err := parseNumber(nt.Val)
	if err != nil {
		return 0, err
	}
	switch ut.Val {
	case "ms":
		return time.Duration(v * float64(time.Millisecond)), nil
	case "s":
		return time.Duration(v * float64(time.Second)), nil
	case "m":
		return time.Duration(v * float64(time.Minute)), nil
	case "h":
		return time.Duration(v * float64(time.Hour)), nil
	case "d":
		return time.Duration(v * 24 * float64(time.Hour)), nil
	case "w":
		return time.Duration(v * 7 * 24 * float64(time.Hour)), nil
	case "y":
		return time.Duration(v * 365 * 24 * float64(time.Hour)), nil
	}
	return 0, p.errorf("unknown duration unit %q", ut.Val)
}
