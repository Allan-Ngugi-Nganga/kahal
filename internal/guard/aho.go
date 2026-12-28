package guard

import "strings"

type ahoNode struct {
	next map[byte]int
	fail int
	out  bool
}

// Aho is a compiled byte-level Aho-Corasick matcher for lowercase ASCII slurs
// and profanity. Match never allocates.
type Aho struct {
	nodes []ahoNode
}

func NewAho(words []string) *Aho {
	a := &Aho{nodes: []ahoNode{{next: map[byte]int{}}}}
	for _, w := range words {
		w = strings.ToLower(strings.TrimSpace(w))
		if w == "" {
			continue
		}
		cur := 0
		for i := 0; i < len(w); i++ {
			c := w[i]
			nxt, ok := a.nodes[cur].next[c]
			if !ok {
				nxt = len(a.nodes)
				a.nodes = append(a.nodes, ahoNode{next: map[byte]int{}})
				a.nodes[cur].next[c] = nxt
			}
			cur = nxt
		}
		a.nodes[cur].out = true
	}
	queue := make([]int, 0, len(a.nodes))
	for c, nxt := range a.nodes[0].next {
		_ = c
		a.nodes[nxt].fail = 0
		queue = append(queue, nxt)
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for c, nxt := range a.nodes[cur].next {
			f := a.nodes[cur].fail
			for f != 0 {
				if _, ok := a.nodes[f].next[c]; ok {
					break
				}
				f = a.nodes[f].fail
			}
			if to, ok := a.nodes[f].next[c]; ok && to != nxt {
				a.nodes[nxt].fail = to
			}
			if a.nodes[a.nodes[nxt].fail].out {
				a.nodes[nxt].out = true
			}
			queue = append(queue, nxt)
		}
	}
	return a
}

func lowerASCII(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

func (a *Aho) Match(s string) bool {
	if a == nil {
		return false
	}
	state := 0
	for i := 0; i < len(s); i++ {
		c := lowerASCII(s[i])
		for state != 0 {
			if _, ok := a.nodes[state].next[c]; ok {
				break
			}
			state = a.nodes[state].fail
		}
		if nxt, ok := a.nodes[state].next[c]; ok {
			state = nxt
		} else {
			state = 0
		}
		if a.nodes[state].out {
			return true
		}
	}
	return false
}
