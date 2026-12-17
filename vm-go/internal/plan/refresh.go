package plan

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const maxNodes = 300

// Fetch downloads a subscription over the host's own network, so that it works
// before the guest has any node. Errors never repeat the link, which carries
// the user's access token.
func Fetch(ctx context.Context, link string) (string, error) {
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", errors.New("订阅链接应以 http:// 或 https:// 开头")
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return "", errors.New("订阅链接无效")
	}
	// Providers choose the format by client; this one gets the URI list.
	request.Header.Set("User-Agent", "v2rayN")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("连不上 %s", u.Host)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s 返回 %d", u.Host, response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, MaxSubscriptionSize+1))
	if err != nil || len(data) > MaxSubscriptionSize {
		return "", errors.New("订阅内容读取失败或超过 2 MB")
	}
	return strings.TrimSpace(string(data)), nil
}

// Changes counts what a merge did.
type Changes struct{ Added, Updated, Removed, Kept, Dropped int }

func sourceID(link string) string {
	sum := sha256.Sum256([]byte(link))
	return hex.EncodeToString(sum[:8])
}

// Merge brings the nodes of one subscription up to date. A node keeps its ID
// when its name is unchanged, so routes keep working. A node that left the
// subscription is deleted unless a route in use still refers to it.
func (p *Plan) Merge(link string, fresh []Node, inUse ...map[string]Rule) Changes {
	var changes Changes
	if len(fresh) == 0 {
		return changes
	}
	source := sourceID(link)
	used := usedNodes(inUse)
	claimed := make([]bool, len(fresh))
	// claim takes the first unclaimed fresh node with this name and protocol.
	claim := func(old Node) (Node, bool) {
		for i, n := range fresh {
			if !claimed[i] && n.Name == old.Name && n.Kind == old.Kind {
				claimed[i] = true
				return n, true
			}
		}
		return Node{}, false
	}
	nodes := make([]Node, 0, len(p.Nodes)+len(fresh))
	ids := make(map[string]bool, len(p.Nodes))
	for _, old := range p.Nodes {
		ids[old.ID] = true
		if old.Source != source {
			nodes = append(nodes, old)
			continue
		}
		if next, ok := claim(old); ok {
			next.ID, next.Source = old.ID, source
			nodes = append(nodes, next)
			changes.Updated++
			continue
		}
		switch {
		case used[old.ID]:
			old.Missing = true
			nodes = append(nodes, old)
			changes.Kept++
		default:
			changes.Removed++
		}
	}
	for i, n := range fresh {
		if claimed[i] {
			continue
		}
		if len(nodes) >= maxNodes {
			changes.Dropped++
			continue
		}
		// 一次刷新会连续合并多份订阅，时钟无法区分同一刻度内新增的节点。
		n.ID = "subscription-" + rand.Text()
		for ids[n.ID] {
			n.ID = "subscription-" + rand.Text()
		}
		ids[n.ID] = true
		n.Source = source
		nodes = append(nodes, n)
		changes.Added++
	}
	p.Nodes = nodes
	for _, saved := range p.Subscriptions {
		if saved == link {
			return changes
		}
	}
	p.Subscriptions = append(p.Subscriptions, link)
	return changes
}

func usedNodes(inUse []map[string]Rule) map[string]bool {
	used := map[string]bool{}
	for _, rules := range inUse {
		for _, rule := range rules {
			for _, list := range [][][]string{rule.Stages, rule.Chains} {
				for _, ids := range list {
					for _, id := range ids {
						used[id] = true
					}
				}
			}
		}
	}
	return used
}

// KeepDraftNodes 保留订阅刷新提交时尚未保存的草稿引用。
func (p *Plan) KeepDraftNodes(before []Node, drafts map[string]Rule) {
	if len(before) == 0 {
		return
	}
	used := usedNodes([]map[string]Rule{drafts})
	for _, n := range p.Nodes {
		delete(used, n.ID)
	}
	for _, n := range before {
		if used[n.ID] && p.Link(n.Source) != "" {
			n.Missing = true
			p.Nodes = append(p.Nodes, n)
		}
	}
}

// Subscription is what the page may know about a saved link: never the link.
type Subscription struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (p Plan) Listed() []Subscription {
	list := []Subscription{}
	for _, link := range p.Subscriptions {
		entry := Subscription{ID: sourceID(link), Name: "订阅"}
		if u, err := url.Parse(link); err == nil && u.Host != "" {
			entry.Name = u.Host
		}
		if name := p.Names[entry.ID]; name != "" {
			entry.Name = name
		}
		list = append(list, entry)
	}
	return list
}

const maxNameRunes = 40

// SourceID is the ID of the subscription saved under link.
func SourceID(link string) string { return sourceID(link) }

// Rename calls a subscription what the user typed; nothing typed goes back to
// the host of its link. It reports whether there is such a subscription.
func (p *Plan) Rename(id, name string) bool {
	if p.Link(id) == "" {
		return false
	}
	runes := []rune(strings.TrimSpace(name))
	name = strings.TrimSpace(string(runes[:min(len(runes), maxNameRunes)]))
	if name == "" {
		delete(p.Names, id)
		return true
	}
	if p.Names == nil {
		p.Names = map[string]string{}
	}
	p.Names[id] = name
	return true
}

// Link returns the saved link with this ID, or "".
func (p Plan) Link(id string) string {
	for _, link := range p.Subscriptions {
		if sourceID(link) == id {
			return link
		}
	}
	return ""
}

// Own reports whether a node belongs to no saved subscription, such as one
// typed in or imported from a file. Only these can be removed one by one.
func (p Plan) Own(n Node) bool { return p.Link(n.Source) == "" }

// Unsubscribe forgets a link and deletes all its nodes, in use or not, so that
// dead ones do not pile up. It reports as Delete does.
func (p *Plan) Unsubscribe(id string, drafts map[string]Rule) (removed int, blocked []string) {
	p.Subscriptions = slices.DeleteFunc(p.Subscriptions, func(link string) bool { return sourceID(link) == id })
	delete(p.Names, id)
	return p.Delete(func(n Node) bool { return n.Source == id }, drafts)
}
