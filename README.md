# iyq — interactive yq

Browse YAML, JSON, XML, TOML (anything [yq](https://github.com/mikefarah/yq) reads) as a collapsible tree in your terminal. The status bar always shows the `yq` command that prints the node under the cursor, with list items picked by `select()` instead of fragile indexes:

```
yq '.items[] | select(.metadata.name == "web" and .metadata.namespace == "prod") | .spec.containers[] | select(.name == "nginx") | .image'
```

## Install

```sh
brew install sjoerdsantema/tap/iyq
```

This also installs `yq`. Update with `brew update && brew upgrade iyq`.

## Usage

```sh
kubectl get pods -A -o yaml | iyq
cat data.json | iyq
iyq config.toml
cat feed.xml | iyq -p xml      # -p: any input format yq supports
```

Use structured output (`-o yaml` / `-o json`). Plain text tables show up as a single string.

## Keys

| Key | Action |
|---|---|
| `↑` `↓` | previous / next line |
| `→` | expand, or step into the first child |
| `←` | collapse, or go to the parent |
| `Tab` / `Shift+Tab` | next / previous sibling |
| `Space` / `Enter` | toggle node |
| `e` `c` / `E` `C` / `0`–`9` | expand/collapse subtree, whole tree, or to depth N |
| `/` then `n` `N` | live search over keys and values |
| `:` | live yq expression; `Enter` keeps it, `Esc` cancels |
| `y` / `Y` | copy the yq command / the value |
| `s` | switch between `select()` paths and `[index]` paths |
| `p` / `v` | quit and print the expression / the value to stdout |
| `?` | help |
| `q` | quit |

## Development

```sh
go test ./...     # needs yq on PATH
go build
./release.sh v0.2.0   # tag, push, and update the Homebrew formula
```
