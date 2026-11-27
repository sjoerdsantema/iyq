package main

import (
	"reflect"
	"testing"
)

const sample = `
name: demo
spec:
  containers:
    - name: web
      image: nginx:1.27
      ports: [80, 443]
    - name: side car
      image: busybox
  "weird key": true
  empty: null
`

func TestTreeAndPaths(t *testing.T) {
	root, err := load(source{data: []byte(sample)}, ".", false)
	if err != nil {
		t.Fatal(err)
	}
	spec := root.Children[1]
	img := spec.Children[0].Children[0].Children[1]
	if img.Value != "nginx:1.27" || img.VType != 's' {
		t.Fatalf("got %+v", img)
	}
	cases := map[*Node]string{
		root: ".",
		img:  ".spec.containers[0].image",
		spec.Children[0].Children[0].Children[2].Children[1]: ".spec.containers[0].ports[1]",
		spec.Children[1]: `.spec["weird key"]`,
	}
	for n, want := range cases {
		if got := fullPath(n, root, ""); got != want {
			t.Errorf("path = %q, want %q", got, want)
		}
		// every path must resolve back to the same value through yq
		out, err := runYq(source{data: []byte(sample)}, fullPath(n, root, ""), "-o=json", "-I=0")
		if err != nil {
			t.Fatalf("%s: %v", fullPath(n, root, ""), err)
		}
		back, _ := parseStream(out, false)
		if valueText(back, true) != valueText(n, true) {
			t.Errorf("roundtrip mismatch for %s", fullPath(n, root, ""))
		}
	}
	// key order preserved
	if root.Children[0].Key != "name" || root.Children[1].Key != "spec" {
		t.Error("key order not preserved")
	}
}

func TestMultiDocAndQuery(t *testing.T) {
	src := source{data: []byte("a: 1\n---\na: 2\n")}
	root, _ := load(src, ".", false)
	if root.Kind != Docs || len(root.Children) != 2 {
		t.Fatalf("expected 2 docs, got %+v", root)
	}
	p := fullPath(root.Children[1].Children[0], root, "")
	out, err := runYq(src, p)
	if err != nil || string(out) != "2\n" {
		t.Fatalf("%s -> %q %v", p, out, err)
	}
	q, err := load(source{data: []byte(sample)}, ".spec.containers[] | .name", true)
	if err != nil || q.Kind != Docs || len(q.Children) != 2 || !q.Results {
		t.Fatalf("query: %+v %v", q, err)
	}
	if _, err := load(source{data: []byte(sample)}, ".spec[[[", true); err == nil {
		t.Fatal("expected error")
	}
}

func TestParseKeys(t *testing.T) {
	got := parseKeys([]byte("\x1b[A\x1b[B\t\x1b[Z\x1b[C\x1b[D q\r\x1b\x1b[6~é"))
	want := []string{"up", "down", "tab", "shift+tab", "right", "left", " ", "q", "enter", "esc", "pgdn", "é"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
}

func TestValueYAML(t *testing.T) {
	root, _ := load(source{data: []byte(sample)}, ".", false)
	got := valueText(root.Children[1].Children[0].Children[0], false)
	want := "name: web\nimage: nginx:1.27\nports:\n  - 80\n  - 443"
	if got != want {
		t.Fatalf("got:\n%s", got)
	}
}
