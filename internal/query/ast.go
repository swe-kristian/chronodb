// Copyright (c) 2026 Kristian Raymund A. Espedido
// SPDX-License-Identifier: Apache-2.0

// Package query implements a PromQL subset: lexer, recursive-descent parser
// and an evaluator over a storage interface.
package query

import (
	"time"

	"github.com/swe-kristian/chronodb/internal/index"
)

// Node is a parsed expression.
type Node interface{ node() }

type (
	NumberLiteral struct{ Val float64 }
	StringLiteral struct{ Val string }
	UnaryExpr     struct {
		Op   ItemType
		Expr Node
	}
	BinaryExpr struct {
		Op         ItemType
		LHS, RHS   Node
		Matching   *VectorMatching
		ReturnBool bool
	}
	VectorSelector struct {
		Name     string
		Matchers []index.Matcher
		Range    time.Duration
		Offset   time.Duration
	}
	AggregateExpr struct {
		Op       string
		Expr     Node
		Grouping []string
		Without  bool
	}
	Call struct {
		Func string
		Args []Node
	}
)

func (*NumberLiteral) node()  {}
func (*StringLiteral) node()  {}
func (*UnaryExpr) node()      {}
func (*BinaryExpr) node()     {}
func (*VectorSelector) node() {}
func (*AggregateExpr) node()  {}
func (*Call) node()           {}

// MatchCard describes the cardinality of a vector-vector match.
type MatchCard int

const (
	CardOneToOne MatchCard = iota
	CardManyToOne
	CardOneToMany
)

// VectorMatching carries the on/ignoring and group_left/group_right modifiers.
type VectorMatching struct {
	On             bool
	MatchingLabels []string
	Card           MatchCard
	Include        []string
}
