package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
)

type Kind int

const (
	Scalar Kind = iota
	Object
	Array
	Docs // synthetic root holding several documents / query results
)

type Node struct {
	Key      string // display label
	Seg      string // yq path segment, e.g. `.name`, `[0]`, `."my key"`
	Kind     Kind
	Value    string // scalar value
	VType    byte   // 's' string, 'n' number, 'b' bool, 'z' null
	Children []*Node
	Parent   *Node
	Depth    int
	Index    int // position among siblings
	Order    int // pre-order index in the whole tree
	Expanded bool
	Results  bool // Docs root holds query results rather than input documents
}

func (n *Node) IsContainer() bool { return n.Kind != Scalar }

// ---- yq bridge -------------------------------------------------------------

type source struct {
	file   string
	data   []byte
	format string // passed to yq as -p, empty = yq default
}

func runYq(src source, expr string, extra ...string) ([]byte, error) {
	args := []string{}
	if src.format != "" {
		args = append(args, "-p="+src.format)
	}
	args = append(args, extra...)
	args = append(args, expr)
	cmd := exec.Command("yq", args...)
	if src.file != "" {
		cmd.Args = append(cmd.Args, src.file)
	} else {
		cmd.Stdin = bytes.NewReader(src.data)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		msg = strings.TrimPrefix(strings.SplitN(msg, "\n", 2)[0], "Error: ")
		return nil, errors.New(msg)
	}
	return stdout.Bytes(), nil
}

// load evaluates expr with yq and turns the JSON output into a tree.
func load(src source, expr string, results bool) (*Node, error) {
	out, err := runYq(src, expr, "-o=json", "-I=0")
	if err != nil {
		return nil, err
	}
	return parseStream(out, results)
}

// ---- JSON stream -> ordered tree ---------------------------------------------

func parseStream(data []byte, results bool) (*Node, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var docs []*Node
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		n, err := parseTok(dec, tok)
		if err != nil {
			return nil, err
		}
		docs = append(docs, n)
	}
	var root *Node
	if len(docs) == 1 {
		root = docs[0]
		root.Key = "."
	} else {
		root = &Node{Kind: Docs, Results: results}
		if results {
			root.Key = "results"
		} else {
			root.Key = "documents"
		}
		for i, d := range docs {
			d.Key = fmt.Sprintf("--- %d", i)
			d.Seg = fmt.Sprintf("[%d]", i)
			root.Children = append(root.Children, d)
		}
	}
	order := 0
	finalize(root, nil, 0, 0, &order)
	return root, nil
}

func parseTok(dec *json.Decoder, tok json.Token) (*Node, error) {
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			n := &Node{Kind: Object}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, _ := kt.(string)
				vt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				c, err := parseTok(dec, vt)
				if err != nil {
					return nil, err
				}
				c.Key, c.Seg = key, keySeg(key)
				n.Children = append(n.Children, c)
			}
			_, err := dec.Token()
			return n, err
		case '[':
			n := &Node{Kind: Array}
			for i := 0; dec.More(); i++ {
				vt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				c, err := parseTok(dec, vt)
				if err != nil {
					return nil, err
				}
				c.Key = fmt.Sprintf("[%d]", i)
				c.Seg = c.Key
				n.Children = append(n.Children, c)
			}
			_, err := dec.Token()
			return n, err
		}
	case string:
		return &Node{Value: t, VType: 's'}, nil
	case json.Number:
		return &Node{Value: t.String(), VType: 'n'}, nil
	case bool:
		return &Node{Value: fmt.Sprint(t), VType: 'b'}, nil
	case nil:
		return &Node{Value: "null", VType: 'z'}, nil
	}
	return nil, fmt.Errorf("unexpected token %v", tok)
}

func finalize(n, parent *Node, depth, idx int, order *int) {
	n.Parent, n.Depth, n.Index, n.Order = parent, depth, idx, *order
	*order++
	for i, c := range n.Children {
		finalize(c, n, depth+1, i, order)
	}
}

var plainKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func keySeg(k string) string {
	if plainKey.MatchString(k) {
		return "." + k
	}
	return `["` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(k) + `"]`
}

// ---- paths & values ------------------------------------------------------------

// relPath is the yq path of n within the displayed tree.
func relPath(n *Node) (docIdx int, path string) {
	docIdx = -1
	var segs []string
	for c := n; c.Parent != nil; c = c.Parent {
		if c.Parent.Kind == Docs {
			docIdx = c.Index
			break
		}
		segs = append(segs, c.Seg)
	}
	for i, j := 0, len(segs)-1; i < j; i, j = i+1, j-1 {
		segs[i], segs[j] = segs[j], segs[i]
	}
	path = strings.Join(segs, "")
	if strings.HasPrefix(path, "[") {
		path = "." + path
	}
	return docIdx, path
}

// fullPath is an expression that yields n's value from the original input.
func fullPath(n *Node, root *Node, query string) string {
	docIdx, p := relPath(n)
	if n.Kind == Docs {
		if query != "" {
			return query
		}
		return "."
	}
	join := func(a, b string) string {
		if b == "" {
			return a
		}
		return a + " | " + b
	}
	switch {
	case docIdx >= 0 && root.Results:
		return join(fmt.Sprintf("[%s] | .[%d]", query, docIdx), p)
	case docIdx >= 0:
		base := fmt.Sprintf("select(di == %d)", docIdx)
		if query != "" {
			base = query + " | " + base
		}
		return join(base, p)
	case query != "":
		return join(query, p)
	case p == "":
		return "."
	}
	return p
}

func writeJSON(b *bytes.Buffer, n *Node) {
	switch n.Kind {
	case Object:
		b.WriteByte('{')
		for i, c := range n.Children {
			if i > 0 {
				b.WriteByte(',')
			}
			writeStr(b, c.Key)
			b.WriteByte(':')
			writeJSON(b, c)
		}
		b.WriteByte('}')
	case Array, Docs:
		b.WriteByte('[')
		for i, c := range n.Children {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSON(b, c)
		}
		b.WriteByte(']')
	default:
		if n.VType == 's' {
			writeStr(b, n.Value)
		} else {
			b.WriteString(n.Value)
		}
	}
}

func writeStr(b *bytes.Buffer, s string) {
	enc := json.NewEncoder(b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	b.Truncate(b.Len() - 1) // drop trailing newline
}

// valueText renders n as YAML (or JSON when the input was JSON).
func valueText(n *Node, asJSON bool) string {
	if n.Kind == Scalar {
		return n.Value
	}
	var b bytes.Buffer
	writeJSON(&b, n)
	if asJSON {
		var out bytes.Buffer
		if json.Indent(&out, b.Bytes(), "", "  ") == nil {
			return out.String()
		}
		return b.String()
	}
	out, err := runYq(source{data: b.Bytes(), format: "json"}, ".", "-P", "-o=yaml")
	if err != nil {
		return b.String()
	}
	return strings.TrimRight(string(out), "\n")
}

func countNodes(n *Node) int {
	c := 1
	for _, ch := range n.Children {
		c += countNodes(ch)
	}
	return c
}

func walk(n *Node, f func(*Node)) {
	f(n)
	for _, c := range n.Children {
		walk(c, f)
	}
}
