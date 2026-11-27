package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"unicode/utf8"
)

// version is set at build time with -ldflags "-X main.version=..."
var version = "dev"

const usage = `iyq - interactive yq tree viewer

Usage:
  cat file.yaml | iyq [-p format]
  iyq [-p format] file

Flags:
  -p format   input format passed to yq (yaml, json, xml, toml, props, csv, ...)
  -version    print version

Press ? inside iyq for key bindings.
`

const helpText = `
  Navigation
    ↑ / k            previous line
    ↓ / j            next line
    → / l            expand, or step into first child
    ← / h            collapse, or go to parent
    tab              next sibling (skips over the current subtree)
    shift+tab        previous sibling, or parent
    pgup / pgdn      page up / down     (also ctrl+b / ctrl+f)
    ctrl+u / ctrl+d  half page up / down
    home / g         top
    end / G          bottom

  Folding
    space / enter    toggle node
    e / c            expand / collapse everything under the cursor
    E / C            expand / collapse the whole tree
    0-9              expand to depth N

  Search & query
    /                search keys and values (live), n / N next / previous
    :                yq expression (live preview), enter keeps it, esc cancels
    esc              clear search / drop the active yq expression

  Output
    y                copy the yq command for the current node to clipboard
    Y                copy value of the current node to clipboard
    s                switch between select() paths and [index] paths
    p                quit and print the yq expression to stdout
    v                quit and print the value to stdout

    q / ctrl+c       quit

  Press any key to return.`

const (
	modeNormal = iota
	modeSearch
	modeQuery
	modeHelp
)

// ANSI styles
const (
	stKey     = "\x1b[38;5;75m"
	stIdx     = "\x1b[38;5;110m"
	stStr     = "\x1b[38;5;114m"
	stNum     = "\x1b[38;5;215m"
	stBool    = "\x1b[38;5;176m"
	stNull    = "\x1b[38;5;244m"
	stDim     = "\x1b[38;5;242m"
	stMarker  = "\x1b[38;5;245m"
	stMatch   = "\x1b[48;5;94;38;5;230m"
	bgSel     = "\x1b[48;5;237m"
	stStatus  = "\x1b[48;5;24;38;5;255m"
	stBadge   = "\x1b[48;5;130;38;5;255;1m"
	stErr     = "\x1b[38;5;203m"
	stOK      = "\x1b[38;5;114m"
	stHelpKey = "\x1b[38;5;75m"
)

type queryResult struct {
	gen  int
	expr string
	root *Node
	err  error
}

type App struct {
	tty    *os.File
	w, h   int
	src    source
	asJSON bool

	origRoot *Node
	root     *Node
	rows     []*Node
	cur      *Node
	off      int

	mode    int
	input   []rune
	message string
	msgErr  bool

	search      string
	searchStart *Node

	query        string
	queryGen     int
	results      chan queryResult
	preQRoot     *Node
	preQCur      *Node
	preQuery     string
	pendingError string

	indexMode bool

	quit   bool
	output string
}

// exprFor is the yq expression shown for n: select()-based unless index mode is on.
func (a *App) exprFor(n *Node) string {
	if a.indexMode {
		return fullPath(n, a.root, a.query)
	}
	return selectPath(n, a.root, a.query)
}

func main() {
	format := flag.String("p", "", "input format passed to yq")
	showVersion := flag.Bool("version", false, "print version")
	flag.Usage = func() { fmt.Fprint(os.Stderr, usage) }
	flag.Parse()
	if *showVersion {
		fmt.Println("iyq", version)
		return
	}

	if _, err := exec.LookPath("yq"); err != nil {
		fail("yq not found in PATH (brew install yq)")
	}

	src := source{format: *format}
	switch flag.NArg() {
	case 0:
		if fi, _ := os.Stdin.Stat(); fi.Mode()&os.ModeCharDevice != 0 {
			flag.Usage()
			os.Exit(2)
		}
		data, err := readAll(os.Stdin)
		if err != nil {
			fail(err.Error())
		}
		src.data = data
	case 1:
		src.file = flag.Arg(0)
		if _, err := os.Stat(src.file); err != nil {
			fail(err.Error())
		}
	default:
		flag.Usage()
		os.Exit(2)
	}

	root, err := load(src, ".", false)
	if err != nil {
		fail("yq: " + err.Error())
	}

	asJSON := looksJSON(src)

	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		fail("cannot open terminal: " + err.Error())
	}

	app := &App{
		tty:      tty,
		src:      src,
		asJSON:   asJSON,
		origRoot: root,
		root:     root,
		results:  make(chan queryResult, 8),
	}
	defaultExpand(root)
	app.cur = root
	app.run()

	if app.output != "" {
		fmt.Println(app.output)
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "iyq:", msg)
	os.Exit(1)
}

func readAll(f *os.File) ([]byte, error) {
	var buf []byte
	tmp := make([]byte, 64*1024)
	for {
		n, err := f.Read(tmp)
		buf = append(buf, tmp[:n]...)
		if err != nil {
			if err.Error() == "EOF" {
				return buf, nil
			}
			return buf, err
		}
	}
}

func looksJSON(src source) bool {
	if src.format != "" {
		return src.format == "json"
	}
	data := src.data
	if src.file != "" {
		if strings.HasSuffix(strings.ToLower(src.file), ".json") {
			return true
		}
		f, err := os.Open(src.file)
		if err != nil {
			return false
		}
		defer f.Close()
		data = make([]byte, 512)
		n, _ := f.Read(data)
		data = data[:n]
	}
	s := strings.TrimSpace(string(data))
	return strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[")
}

func defaultExpand(root *Node) {
	all := countNodes(root) <= 2000
	walk(root, func(n *Node) { n.Expanded = all || n.Depth < 2 })
	root.Expanded = true
}

// ---- main loop -------------------------------------------------------------------

func (a *App) run() {
	fd := int(a.tty.Fd())
	old, err := makeRaw(fd)
	if err != nil {
		fail("cannot set raw mode: " + err.Error())
	}
	a.tty.WriteString("\x1b[?1049h\x1b[?25l")
	defer func() {
		a.tty.WriteString("\x1b[0m\x1b[?25h\x1b[?1049l")
		restoreTerm(fd, old)
		if r := recover(); r != nil {
			panic(r)
		}
	}()

	keys := make(chan []byte, 16)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := a.tty.Read(buf)
			if err != nil {
				close(keys)
				return
			}
			b := make([]byte, n)
			copy(b, buf[:n])
			keys <- b
		}
	}()
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM, syscall.SIGHUP)

	a.w, a.h = termSize(fd)
	a.rebuild()
	a.draw()
	for !a.quit {
		select {
		case b, ok := <-keys:
			if !ok {
				return
			}
			for _, k := range parseKeys(b) {
				a.handleKey(k)
				if a.quit {
					break
				}
			}
		case <-winch:
			a.w, a.h = termSize(fd)
		case r := <-a.results:
			a.applyQuery(r)
		case <-term:
			return
		}
		if !a.quit {
			a.draw()
		}
	}
}

// ---- tree state ---------------------------------------------------------------

func (a *App) rebuild() {
	a.rows = a.rows[:0]
	var add func(n *Node)
	add = func(n *Node) {
		a.rows = append(a.rows, n)
		if n.IsContainer() && n.Expanded {
			for _, c := range n.Children {
				add(c)
			}
		}
	}
	add(a.root)
	// if the cursor got hidden by a collapse, move it to its visible ancestor
	for c := a.cur; c != nil; c = c.Parent {
		vis := true
		for p := c.Parent; p != nil; p = p.Parent {
			if !p.Expanded {
				vis = false
				break
			}
		}
		if vis {
			a.cur = c
			return
		}
	}
	a.cur = a.root
}

func (a *App) curIdx() int {
	for i, n := range a.rows {
		if n == a.cur {
			return i
		}
	}
	return 0
}

func (a *App) treeHeight() int {
	if h := a.h - 1 - len(a.statusLines()); h > 0 {
		return h
	}
	return 1
}

func (a *App) moveBy(d int) {
	i := a.curIdx() + d
	if i < 0 {
		i = 0
	}
	if i >= len(a.rows) {
		i = len(a.rows) - 1
	}
	a.cur = a.rows[i]
}

func (a *App) reveal(n *Node) {
	for p := n.Parent; p != nil; p = p.Parent {
		p.Expanded = true
	}
	a.cur = n
	a.rebuild()
}

func setRec(n *Node, v bool) {
	walk(n, func(c *Node) { c.Expanded = v })
}

func (a *App) setRoot(r *Node) {
	a.root = r
	a.cur = r
	a.off = 0
	a.rebuild()
}

// ---- keys ------------------------------------------------------------------------

func parseKeys(b []byte) []string {
	var keys []string
	for i := 0; i < len(b); {
		c := b[i]
		if c == 0x1b {
			if i+1 < len(b) && (b[i+1] == '[' || b[i+1] == 'O') {
				j := i + 2
				for j < len(b) && !(b[j] >= 0x40 && b[j] <= 0x7e) {
					j++
				}
				if j >= len(b) {
					break
				}
				if k := csiName(string(b[i+2 : j+1])); k != "" {
					keys = append(keys, k)
				}
				i = j + 1
				continue
			}
			keys = append(keys, "esc")
			i++
			continue
		}
		switch c {
		case '\r', '\n':
			keys = append(keys, "enter")
		case '\t':
			keys = append(keys, "tab")
		case 0x7f, 0x08:
			keys = append(keys, "backspace")
		case 0x02:
			keys = append(keys, "ctrl+b")
		case 0x03:
			keys = append(keys, "ctrl+c")
		case 0x04:
			keys = append(keys, "ctrl+d")
		case 0x06:
			keys = append(keys, "ctrl+f")
		case 0x15:
			keys = append(keys, "ctrl+u")
		case 0x17:
			keys = append(keys, "ctrl+w")
		default:
			if c >= 0x20 {
				r, size := utf8.DecodeRune(b[i:])
				keys = append(keys, string(r))
				i += size
				continue
			}
		}
		i++
	}
	return keys
}

func csiName(seq string) string {
	switch seq {
	case "1~", "7~":
		return "home"
	case "4~", "8~":
		return "end"
	case "5~":
		return "pgup"
	case "6~":
		return "pgdn"
	case "3~":
		return "delete"
	}
	switch seq[len(seq)-1] {
	case 'A':
		return "up"
	case 'B':
		return "down"
	case 'C':
		return "right"
	case 'D':
		return "left"
	case 'Z':
		return "shift+tab"
	case 'H':
		return "home"
	case 'F':
		return "end"
	}
	return ""
}

func (a *App) handleKey(k string) {
	if k == "ctrl+c" {
		a.quit = true
		return
	}
	switch a.mode {
	case modeHelp:
		a.mode = modeNormal
		return
	case modeSearch, modeQuery:
		a.handlePrompt(k)
		return
	}

	a.message = ""
	n := a.cur
	th := a.treeHeight()
	switch k {
	case "q":
		a.quit = true
	case "?":
		a.mode = modeHelp
	case "up", "k":
		a.moveBy(-1)
	case "down", "j":
		a.moveBy(1)
	case "pgup", "ctrl+b":
		a.moveBy(-th)
	case "pgdn", "ctrl+f":
		a.moveBy(th)
	case "ctrl+u":
		a.moveBy(-th / 2)
	case "ctrl+d":
		a.moveBy(th / 2)
	case "home", "g":
		a.cur = a.rows[0]
	case "end", "G":
		a.cur = a.rows[len(a.rows)-1]
	case "right", "l":
		if n.IsContainer() {
			if !n.Expanded {
				n.Expanded = true
				a.rebuild()
			} else if len(n.Children) > 0 {
				a.cur = n.Children[0]
			}
		}
	case "left", "h":
		if n.IsContainer() && n.Expanded && len(n.Children) > 0 {
			n.Expanded = false
			a.rebuild()
		} else if n.Parent != nil {
			a.cur = n.Parent
		}
	case "tab":
		for c := n; c.Parent != nil; c = c.Parent {
			if c.Index+1 < len(c.Parent.Children) {
				a.cur = c.Parent.Children[c.Index+1]
				break
			}
		}
	case "shift+tab":
		if n.Parent != nil {
			if n.Index > 0 {
				a.cur = n.Parent.Children[n.Index-1]
			} else {
				a.cur = n.Parent
			}
		}
	case " ", "enter":
		if n.IsContainer() {
			n.Expanded = !n.Expanded
			a.rebuild()
		}
	case "e":
		setRec(n, true)
		a.rebuild()
	case "c":
		setRec(n, false)
		a.rebuild()
	case "E":
		setRec(a.root, true)
		a.rebuild()
	case "C":
		setRec(a.root, false)
		a.root.Expanded = true
		a.rebuild()
	case "0", "1", "2", "3", "4", "5", "6", "7", "8", "9":
		d := int(k[0] - '0')
		walk(a.root, func(c *Node) { c.Expanded = c.Depth < d })
		a.rebuild()
	case "/":
		a.mode = modeSearch
		a.input = nil
		a.searchStart = a.cur
	case "n":
		a.jumpMatch(1, false)
	case "N":
		a.jumpMatch(-1, false)
	case ":":
		a.mode = modeQuery
		a.input = []rune(a.query)
		a.preQRoot, a.preQCur, a.preQuery = a.root, a.cur, a.query
		a.pendingError = ""
	case "esc":
		if a.search != "" {
			a.search = ""
		} else if a.query != "" {
			a.query = ""
			a.setRoot(a.origRoot)
			a.flash("yq expression cleared", false)
		}
	case "y":
		a.copy(a.yqCommand(a.exprFor(n)), "command")
	case "s":
		a.indexMode = !a.indexMode
		if a.indexMode {
			a.flash("showing index paths", false)
		} else {
			a.flash("showing select() paths", false)
		}
	case "Y":
		a.copy(valueText(n, a.asJSON), "value")
	case "p":
		a.output = a.exprFor(n)
		a.quit = true
	case "v":
		a.output = valueText(n, a.asJSON)
		a.quit = true
	}
}

func (a *App) handlePrompt(k string) {
	changed := false
	switch k {
	case "esc":
		if a.mode == modeSearch {
			a.search = ""
			if a.searchStart != nil {
				a.cur = a.searchStart
			}
		} else {
			a.queryGen++ // ignore in-flight results
			a.query = a.preQuery
			a.root = a.preQRoot
			a.cur = a.preQCur
			a.rebuild()
		}
		a.mode = modeNormal
		return
	case "enter":
		if a.mode == modeQuery && a.pendingError != "" {
			a.flash(a.pendingError, true)
		}
		a.mode = modeNormal
		return
	case "backspace":
		if len(a.input) > 0 {
			a.input = a.input[:len(a.input)-1]
			changed = true
		}
	case "ctrl+u":
		a.input, changed = nil, true
	case "ctrl+w":
		s := strings.TrimRight(string(a.input), " ")
		if i := strings.LastIndexAny(s, " .|[("); i >= 0 {
			s = s[:i]
		} else {
			s = ""
		}
		a.input, changed = []rune(s), true
	default:
		if utf8.RuneCountInString(k) == 1 {
			a.input = append(a.input, []rune(k)...)
			changed = true
		} else if a.mode == modeSearch {
			// let navigation keys through while searching
			a.mode = modeNormal
			a.handleKey(k)
			return
		}
	}
	if !changed {
		return
	}
	if a.mode == modeSearch {
		a.search = string(a.input)
		if a.searchStart != nil {
			a.cur = a.searchStart
		}
		a.jumpMatch(1, true)
	} else {
		a.startQuery(string(a.input))
	}
}

// ---- search ------------------------------------------------------------------------

func matches(n *Node, term string) bool {
	if term == "" {
		return false
	}
	t := strings.ToLower(term)
	if n.Parent != nil && strings.Contains(strings.ToLower(n.Key), t) {
		return true
	}
	return n.Kind == Scalar && strings.Contains(strings.ToLower(n.Value), t)
}

func (a *App) jumpMatch(dir int, inclusive bool) {
	if a.search == "" {
		return
	}
	var all []*Node
	walk(a.root, func(n *Node) {
		if matches(n, a.search) {
			all = append(all, n)
		}
	})
	if len(all) == 0 {
		a.flash("no matches for "+a.search, true)
		return
	}
	pos := a.cur.Order
	var target *Node
	idx := 0
	if dir > 0 {
		for i, n := range all {
			if n.Order > pos || (inclusive && n.Order == pos) {
				target, idx = n, i
				break
			}
		}
		if target == nil {
			target, idx = all[0], 0
		}
	} else {
		for i := len(all) - 1; i >= 0; i-- {
			if all[i].Order < pos {
				target, idx = all[i], i
				break
			}
		}
		if target == nil {
			target, idx = all[len(all)-1], len(all)-1
		}
	}
	a.reveal(target)
	a.flash(fmt.Sprintf("match %d/%d", idx+1, len(all)), false)
}

// ---- live yq query ------------------------------------------------------------------

func (a *App) startQuery(expr string) {
	a.queryGen++
	gen := a.queryGen
	if t := strings.TrimSpace(expr); t == "" || t == "." {
		a.results <- queryResult{gen: gen, expr: "", root: a.origRoot}
		return
	}
	go func() {
		root, err := load(a.src, expr, true)
		a.results <- queryResult{gen: gen, expr: expr, root: root, err: err}
	}()
}

func (a *App) applyQuery(r queryResult) {
	if r.gen != a.queryGen {
		return
	}
	if r.err != nil {
		a.pendingError = r.err.Error()
		return
	}
	a.pendingError = ""
	a.query = strings.TrimSpace(r.expr)
	if r.root != a.origRoot {
		defaultExpand(r.root)
	}
	a.setRoot(r.root)
}

// ---- clipboard ------------------------------------------------------------------------

func (a *App) copy(text, what string) {
	for _, c := range [][]string{{"pbcopy"}, {"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "-ib"}} {
		if _, err := exec.LookPath(c[0]); err != nil {
			continue
		}
		cmd := exec.Command(c[0], c[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if cmd.Run() == nil {
			first := strings.SplitN(text, "\n", 2)[0]
			if len(first) < len(text) {
				first += " …"
			}
			a.flash("copied "+what+": "+first, false)
			return
		}
	}
	a.flash("no clipboard tool found", true)
}

func (a *App) flash(msg string, isErr bool) {
	a.message, a.msgErr = msg, isErr
}
