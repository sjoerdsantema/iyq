package main

import (
	"bytes"
	"fmt"
	"strings"
)

// Fields tried first when looking for something that identifies an array element.
var preferredFields = [][]string{
	{"name"}, {"metadata", "name"}, {"id"}, {"key"}, {"metadata", "namespace"},
}

type field struct {
	path []string
	node *Node
}

func child(n *Node, key string) *Node {
	if n == nil || n.Kind != Object {
		return nil
	}
	for _, c := range n.Children {
		if c.Key == key {
			return c
		}
	}
	return nil
}

func lookup(n *Node, path []string) *Node {
	for _, k := range path {
		n = child(n, k)
	}
	if n == nil || n.Kind != Scalar || n.VType == 'z' {
		return nil
	}
	return n
}

func literal(n *Node) string {
	if n.VType == 's' {
		var b bytes.Buffer
		writeStr(&b, n.Value)
		return b.String()
	}
	return n.Value
}

func fieldExpr(path []string) string {
	var b strings.Builder
	for _, k := range path {
		b.WriteString(keySeg(k))
	}
	s := b.String()
	if strings.HasPrefix(s, "[") {
		s = "." + s
	}
	return s
}

func sameScalar(a, b *Node) bool {
	return a != nil && b != nil && a.VType == b.VType && a.Value == b.Value
}

// discriminator returns a select(...) that matches el and none of its siblings.
func discriminator(el *Node) (string, bool) {
	sibs := el.Parent.Children
	if el.Kind == Scalar {
		if el.VType == 'z' {
			return "", false
		}
		for _, s := range sibs {
			if s != el && sameScalar(s, el) {
				return "", false
			}
		}
		return "select(. == " + literal(el) + ")", true
	}
	if el.Kind != Object {
		return "", false
	}
	// .field on a non-object sibling makes yq error out
	for _, s := range sibs {
		if s.Kind != Object {
			return "", false
		}
	}

	// candidate fields: preferred ones first, then the element's own scalar keys
	var cands []field
	seen := map[string]bool{}
	add := func(p []string) {
		k := strings.Join(p, "\x00")
		if seen[k] {
			return
		}
		if v := lookup(el, p); v != nil {
			seen[k] = true
			cands = append(cands, field{p, v})
		}
	}
	for _, p := range preferredFields {
		add(p)
	}
	for _, c := range el.Children {
		add([]string{c.Key})
	}

	unique := func(fs ...field) bool {
		for _, s := range sibs {
			if s == el {
				continue
			}
			all := true
			for _, f := range fs {
				if !sameScalar(lookup(s, f.path), f.node) {
					all = false
					break
				}
			}
			if all {
				return false
			}
		}
		return true
	}
	cond := func(f field) string { return fieldExpr(f.path) + " == " + literal(f.node) }

	for _, f := range cands {
		if unique(f) {
			return "select(" + cond(f) + ")", true
		}
	}
	limit := len(cands)
	if limit > 8 {
		limit = 8
	}
	for i := 0; i < limit; i++ {
		for j := i + 1; j < limit; j++ {
			if unique(cands[i], cands[j]) {
				return "select(" + cond(cands[i]) + " and " + cond(cands[j]) + ")", true
			}
		}
	}
	return "", false
}

// selectPath is a yq expression for n that picks array elements with select()
// on an identifying field instead of by index, wherever that is possible.
func selectPath(n, root *Node, query string) string {
	var chain []*Node
	for c := n; c != nil && c.Parent != nil; c = c.Parent {
		chain = append([]*Node{c}, chain...)
	}
	var stages []string
	if query != "" {
		stages = append(stages, query)
	}
	if len(chain) == 0 {
		if query != "" {
			return query
		}
		return "."
	}

	cur := ""
	flush := func() {
		if cur != "" {
			if !strings.HasPrefix(cur, ".") {
				cur = "." + cur
			}
			stages = append(stages, cur)
			cur = ""
		}
	}
	for i, c := range chain {
		if i == 0 && root.Kind == Docs {
			if sel, ok := discriminator(c); ok {
				stages = append(stages, sel)
			} else if root.Results {
				stages = []string{"[" + query + "]", fmt.Sprintf(".[%d]", c.Index)}
			} else {
				stages = append(stages, fmt.Sprintf("select(di == %d)", c.Index))
			}
			continue
		}
		if c.Parent.Kind == Array {
			if sel, ok := discriminator(c); ok {
				cur += "[]"
				flush()
				stages = append(stages, sel)
				continue
			}
		}
		cur += c.Seg
	}
	flush()
	return strings.Join(stages, " | ")
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// yqCommand is the full command line that prints expr.
func (a *App) yqCommand(expr string) string {
	cmd := "yq "
	if a.src.format != "" {
		cmd += "-p=" + a.src.format + " "
	}
	cmd += shellQuote(expr)
	if a.src.file != "" {
		cmd += " " + shellQuote(a.src.file)
	}
	return cmd
}
