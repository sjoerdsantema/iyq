package main

import "testing"

const podList = `
apiVersion: v1
kind: List
items:
  - metadata: {name: web, namespace: prod, labels: {app: web}}
    spec:
      containers:
        - name: nginx
          image: nginx:1.27
          ports: [{containerPort: 80}, {containerPort: 443}]
          args: ["-v", "-v", "--x"]
        - name: "it's \"quoted\""
          image: busybox
  - metadata: {name: web, namespace: staging}
    spec:
      containers:
        - name: nginx
          image: nginx:1.26
  - metadata: {name: db, namespace: prod}
    spec:
      containers: [{image: postgres}, {image: postgres}]
`

// Every select path must evaluate (through real yq) to exactly the node it was built for.
func checkAll(t *testing.T, src source, root *Node, query string) {
	t.Helper()
	walk(root, func(n *Node) {
		if n == root && n.Kind == Docs {
			return
		}
		expr := selectPath(n, root, query)
		out, err := runYq(src, expr, "-o=json", "-I=0")
		if err != nil {
			t.Errorf("%s: %v", expr, err)
			return
		}
		got, err := parseStream(out, false)
		if err != nil || got.Kind == Docs {
			t.Errorf("%s: expected exactly one result, got %q", expr, out)
			return
		}
		if valueText(got, true) != valueText(n, true) {
			t.Errorf("%s: value mismatch", expr)
		}
	})
}

func TestSelectPathsResolve(t *testing.T) {
	src := source{data: []byte(podList)}
	root, err := load(src, ".", false)
	if err != nil {
		t.Fatal(err)
	}
	checkAll(t, src, root, "")

	// spot-check the shape of a few
	img := root.Children[2].Children[0].Children[1].Children[0].Children[0].Children[1]
	want := `.items[] | select(.metadata.name == "web" and .metadata.namespace == "prod") | .spec.containers[] | select(.name == "nginx") | .image`
	if got := selectPath(img, root, ""); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	db := root.Children[2].Children[2]
	if got := selectPath(db, root, ""); got != `.items[] | select(.metadata.name == "db")` {
		t.Errorf("got %s", got)
	}
}

func TestSelectPathsMultiDocAndQuery(t *testing.T) {
	src := source{data: []byte("name: a\nv: 1\n---\nname: b\nv: 1\n---\n[1, 1]\n")}
	root, _ := load(src, ".", false)
	checkAll(t, src, root, "")

	psrc := source{data: []byte(podList)}
	q := ".items[] | .spec.containers[]"
	qroot, err := load(psrc, q, true)
	if err != nil {
		t.Fatal(err)
	}
	checkAll(t, psrc, qroot, q)
}

func TestShellQuote(t *testing.T) {
	if got := shellQuote(`select(.name == "it's")`); got != `'select(.name == "it'\''s")'` {
		t.Fatal(got)
	}
}
