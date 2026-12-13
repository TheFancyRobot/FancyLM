package pricing

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

// Lineage caches confirmed edges. A known merge is a terminal node. Failed
// network requests are retried on the next sync, never during inference.
type Lineage struct {
	Parents map[string]string
	roots   map[string]string
	fetch   func(context.Context, string) (string, bool)
}

func NewLineage(cached map[string]string, paths map[string]string) *Lineage {
	l := &Lineage{Parents: make(map[string]string), roots: make(map[string]string)}
	maps.Copy(l.Parents, cached)
	for id, path := range paths {
		repo := repository(id, path)
		key := fmt.Sprintf("local:%x", sha256.Sum256([]byte(id+"\x00"+path)))
		root := repo
		if path != "" {
			if base, ok := localParent(path); ok {
				if strings.EqualFold(base, repo) {
					base = ""
				}
				l.Parents[key] = base
				if repo != "" {
					l.Parents[repo] = base
				}
			}
			if _, ok := l.Parents[key]; ok {
				root = key
			}
		}
		l.roots[id] = root
	}
	return l
}

func repository(id, path string) string {
	for _, component := range strings.Split(filepath.ToSlash(path), "/") {
		if parts := strings.Split(component, "--"); len(parts) == 3 && parts[0] == "models" {
			repo := parts[1] + "/" + parts[2]
			if repoID.MatchString(repo) {
				return repo
			}
		}
	}
	repo, _, _ := strings.Cut(id, ":")
	if strings.HasPrefix(repo, "local/") || strings.HasPrefix(repo, "library/") || !repoID.MatchString(repo) {
		return ""
	}
	return repo
}

func (l *Lineage) Chain(id string) []string {
	var chain []string
	seen := map[string]bool{}
	for node := l.roots[id]; node != "" && len(chain) < 8; {
		seen[strings.ToLower(node)] = true
		parent := l.Parents[node]
		if parent == "" || seen[strings.ToLower(parent)] {
			break
		}
		chain = append(chain, parent)
		node = parent
	}
	return chain
}

// Resolve only missing edges. Limit requests across the whole catalog and
// stop at a single pricing identity, a merge, a cycle or eight generations.
func (l *Lineage) Resolve(ctx context.Context, ids []string, idx *Index) {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	attempted := map[string]bool{}
	fetch := l.fetch
	if fetch == nil {
		fetch = fetchParent
	}
	for _, id := range ids {
		node := l.roots[id]
		for depth := 0; node != "" && depth < 8 && ctx.Err() == nil; depth++ {
			if depth > 0 && len(idx.byName[normalized(node)]) > 0 {
				break
			}
			parent, known := l.Parents[node]
			if !known {
				if !repoID.MatchString(node) || attempted[node] || len(attempted) >= 64 {
					break
				}
				attempted[node] = true
				var ok bool
				parent, ok = fetch(ctx, node)
				if !ok {
					break
				}
				l.Parents[node] = parent
			}
			node = parent
		}
	}
}

func fetchParent(ctx context.Context, repo string) (string, bool) {
	if !repoID.MatchString(repo) {
		return "", false
	}
	body, err := download(ctx, "https://huggingface.co/api/models/"+repo+"?expand=cardData", "")
	if err != nil {
		return "", false
	}
	defer body.Close()
	data, err := io.ReadAll(io.LimitReader(body, 1<<20))
	if err != nil || !gjson.ValidBytes(data) {
		return "", false
	}
	return cardParent(gjson.GetBytes(data, "cardData"))
}

func cardParent(card gjson.Result) (string, bool) {
	if !card.IsObject() {
		return "", false
	}
	if card.Get("base_model_relation").String() == "merge" {
		return "", true
	}
	base := card.Get("base_model")
	if base.IsArray() {
		items := base.Array()
		if len(items) != 1 {
			return "", true
		}
		base = items[0]
	}
	if base.Type == gjson.String && repoID.MatchString(base.Str) {
		return base.Str, true
	}
	return "", false
}
