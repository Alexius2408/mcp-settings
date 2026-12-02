package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Choices: a connector can point a list field at a file of things to pick
// from, such as the Example bridge's list of groups and contacts. The app
// searches it by name; only the values picked are written to the settings.

type choice struct {
	Value  string `json:"value"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
}

type choiceList struct {
	Updated string   `json:"updated"`
	Choices []choice `json:"choices"`
	byValue map[string]choice
}

const (
	maxChoicesSize = 8 << 20
	maxResults     = 30
)

var errNoChoices = errors.New("the list to search isn't there yet")

// choicesFile resolves a field's choices file. It must lie in ~/.config or
// ~/.local/state, and not among the settings app's own files.
func (m *Manifest) choicesFile(p Paths, f Field) (string, error) {
	if !strings.HasPrefix(f.Choices, "~/") {
		return "", errors.New(`choices must start with "~/"`)
	}

	path := filepath.Clean(p.expand(f.Choices))
	roots := []string{filepath.Join(p.Home, ".config"), filepath.Join(p.Home, ".local", "state")}

	ok := false
	for _, r := range roots {
		if within(path, r) {
			ok = true
		}
	}

	if !ok {
		return "", errors.New("choices must be inside ~/.config or ~/.local/state")
	}

	if path == p.Config || within(path, p.Config) || path == p.State || within(path, p.State) {
		return "", errors.New("choices must not be one of the settings app's own files")
	}

	return path, nil
}

var choiceCache struct {
	sync.Mutex
	path string
	mod  time.Time
	size int64
	list *choiceList
}

// loadChoices reads a choices file, from a cache while it is unchanged. Like
// connector files, it must be a real file of this user that others can't
// change.
func loadChoices(path string) (*choiceList, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errNoChoices
	}

	if err != nil {
		return nil, err
	}

	switch {
	case !info.Mode().IsRegular():
		return nil, fmt.Errorf("%s is not a plain file", filepath.Base(path))
	case info.Mode().Perm()&0o022 != 0:
		return nil, fmt.Errorf("%s can be changed by other users", filepath.Base(path))
	case info.Size() > maxChoicesSize:
		return nil, fmt.Errorf("%s is larger than 8 MiB", filepath.Base(path))
	}

	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return nil, fmt.Errorf("%s belongs to another user", filepath.Base(path))
	}

	choiceCache.Lock()
	defer choiceCache.Unlock()

	if choiceCache.list != nil && choiceCache.path == path && choiceCache.mod.Equal(info.ModTime()) && choiceCache.size == info.Size() {
		return choiceCache.list, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var list choiceList
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}

	list.byValue = make(map[string]choice, len(list.Choices))
	kept := list.Choices[:0]

	for _, c := range list.Choices {
		if c.Value == "" || checkWritable(c.Value) != nil || strings.Contains(c.Value, ",") {
			continue
		}

		if c.Label == "" {
			c.Label = c.Value
		}

		kept = append(kept, c)
		list.byValue[c.Value] = c
	}

	list.Choices = kept
	choiceCache.path, choiceCache.mod, choiceCache.size, choiceCache.list = path, info.ModTime(), info.Size(), &list

	return &list, nil
}

// splitList splits a stored list value into its items, without empties or
// repeats.
func splitList(v string) []string {
	var out []string

	seen := map[string]bool{}

	for item := range strings.SplitSeq(v, ",") {
		item = strings.TrimSpace(item)
		if item != "" && !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}

	return out
}

// describe names the items of a list, from the choices where possible.
func describe(items []string, list *choiceList) []choice {
	out := make([]choice, 0, len(items))

	for _, v := range items {
		c, ok := choice{}, false
		if list != nil {
			c, ok = list.byValue[v]
		}

		if !ok {
			c = choice{Value: v, Label: v}
			if isDigits(v) {
				c.Label = "+" + v
			}
		}

		out = append(out, c)
	}

	return out
}

// search finds the choices whose name, detail or value contain every word
// of q, ignoring case and accents: "mike" finds "Mike Tyler" and "Mike
// (Work)". Names starting with the query come first.
func (l *choiceList) search(q string) ([]choice, int) {
	words := strings.Fields(fold(q))
	if len(words) == 0 {
		return []choice{}, 0
	}

	type hit struct {
		c    choice
		rank int
	}

	var hits []hit

	for _, c := range l.Choices {
		label := fold(c.Label)
		hay := label + " " + fold(c.Detail) + " " + fold(c.Value)

		if !matchesAll(hay, words) {
			continue
		}

		rank := 2

		switch {
		case strings.HasPrefix(label, words[0]):
			rank = 0
		case strings.Contains(" "+label, " "+words[0]):
			rank = 1
		}

		hits = append(hits, hit{c, rank})
	}

	sort.SliceStable(hits, func(i, j int) bool { return hits[i].rank < hits[j].rank })

	out := make([]choice, 0, min(len(hits), maxResults))
	for _, h := range hits[:min(len(hits), maxResults)] {
		out = append(out, h.c)
	}

	return out, len(hits)
}

func matchesAll(hay string, words []string) bool {
	for _, w := range words {
		if strings.Contains(hay, w) {
			continue
		}

		// A number typed the national way, 0664 …, is stored as 43664 ….
		if len(w) > 1 && w[0] == '0' && isDigits(w) && strings.Contains(hay, w[1:]) {
			continue
		}

		return false
	}

	return true
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}

	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}

	return true
}

var accents = strings.NewReplacer(
	"à", "a", "á", "a", "â", "a", "ã", "a", "ä", "a", "å", "a", "ā", "a",
	"ç", "c", "ć", "c", "č", "c",
	"è", "e", "é", "e", "ê", "e", "ë", "e", "ē", "e", "ę", "e",
	"ì", "i", "í", "i", "î", "i", "ï", "i", "ī", "i",
	"ñ", "n", "ń", "n",
	"ò", "o", "ó", "o", "ô", "o", "õ", "o", "ö", "o", "ø", "o", "ō", "o",
	"ù", "u", "ú", "u", "û", "u", "ü", "u", "ū", "u",
	"ý", "y", "ÿ", "y",
	"ß", "ss", "š", "s", "ś", "s", "ž", "z", "ź", "z", "ż", "z", "ł", "l", "đ", "d",
)

// fold makes text comparable: lower case, without accents, and the
// separators phone numbers are written with removed between digits.
func fold(s string) string {
	s = accents.Replace(strings.ToLower(s))

	var b strings.Builder

	rs := []rune(s)
	for i, r := range rs {
		if (r == ' ' || r == '-' || r == '/' || r == '(' || r == ')') && i > 0 && i < len(rs)-1 &&
			isDigit(rs[i-1]) && isDigit(rs[i+1]) {
			continue
		}

		if r == '+' && i < len(rs)-1 && isDigit(rs[i+1]) {
			continue
		}

		b.WriteRune(r)
	}

	return b.String()
}

func isDigit(r rune) bool { return r >= '0' && r <= '9' }
