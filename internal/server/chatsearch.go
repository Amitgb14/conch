package server

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Amitgb14/conch/internal/proto"
)

// Find across every chat (chat.search): the journals in the chats folder,
// open chats and closed, and an index beside them saying what each was —
// its agent, session, folder and name — which a journal does not, so a
// closed chat found can be named and opened again where it was.

// chatIndexEntry is what the index keeps of one chat.
type chatIndexEntry struct {
	Agent   string    `json:"agent,omitempty"`
	Session string    `json:"session,omitempty"`
	Cwd     string    `json:"cwd,omitempty"`
	Name    string    `json:"name,omitempty"`
	Updated time.Time `json:"updated,omitempty"`
}

const chatSearchSnippet = 200

func (h *chatHub) indexPath() string { return filepath.Join(h.dir, "index.json") }

func (h *chatHub) readIndexLocked() map[string]chatIndexEntry {
	if h.index != nil {
		return h.index
	}
	h.index = map[string]chatIndexEntry{}
	if b, err := os.ReadFile(h.indexPath()); err == nil {
		_ = json.Unmarshal(b, &h.index)
	}
	return h.index
}

// noteIndex records what chat key is, keeping what was known of it.
func (h *chatHub) noteIndex(key string, e chatIndexEntry) {
	if key == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	idx := h.readIndexLocked()
	was := idx[key]
	if e.Agent == "" {
		e.Agent = was.Agent
	}
	if e.Session == "" {
		e.Session = was.Session
	}
	if e.Cwd == "" {
		e.Cwd = was.Cwd
	}
	if e.Name == "" {
		e.Name = was.Name
	}
	if e.Updated.IsZero() {
		e.Updated = time.Now()
	}
	if e == was {
		return
	}
	idx[key] = e
	if b, err := json.Marshal(idx); err == nil {
		_ = os.MkdirAll(h.dir, 0o700)
		tmp := h.indexPath() + ".tmp"
		if os.WriteFile(tmp, b, 0o600) == nil {
			_ = os.Rename(tmp, h.indexPath())
		}
	}
}

func (h *chatHub) indexEntry(key string) (chatIndexEntry, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	e, ok := h.readIndexLocked()[key]
	return e, ok
}

// openPane is the pane chat key is open in, if any.
func (h *chatHub) openPane(key string) string {
	h.mu.Lock()
	rooms := make([]*chatRoom, 0, len(h.rooms))
	for _, r := range h.rooms {
		rooms = append(rooms, r)
	}
	h.mu.Unlock()
	for _, r := range rooms {
		r.mu.Lock()
		k, p := r.key, r.pane
		r.mu.Unlock()
		if k == key {
			return p
		}
	}
	return ""
}

// search reads every journal, newest first, for all of the query's words.
func (h *chatHub) search(p proto.ChatSearchParams) proto.ChatSearchResult {
	res := proto.ChatSearchResult{Hits: []proto.ChatSearchHit{}}
	words := strings.Fields(strings.ToLower(p.Query))
	if len(words) == 0 {
		return res
	}
	limit := p.Limit
	if limit <= 0 {
		limit = 100
	}
	kinds := map[string]bool{proto.ChatKindUser: true, proto.ChatKindAssistant: true, proto.ChatKindTool: true}
	if len(p.Kinds) > 0 {
		kinds = map[string]bool{}
		for _, k := range p.Kinds {
			kinds[k] = true
		}
	}
	agents := map[string]bool{}
	for _, a := range p.Agents {
		agents[a] = true
	}
	files, _ := filepath.Glob(filepath.Join(h.dir, "*.jsonl"))
	type file struct {
		path string
		at   time.Time
	}
	var fs []file
	for _, f := range files {
		if st, err := os.Stat(f); err == nil {
			fs = append(fs, file{f, st.ModTime()})
		}
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].at.After(fs[j].at) })
	for _, f := range fs {
		key := strings.TrimSuffix(filepath.Base(f.path), ".jsonl")
		agent, session, _ := strings.Cut(key, "-")
		if len(agents) > 0 && !agents[agent] {
			continue
		}
		e, _ := h.indexEntry(key)
		pane := ""
		for _, it := range journalItems(f.path) {
			if !kinds[it.Kind] || it.Meta["rewound"] != "" {
				continue
			}
			text := it.Text
			if it.Kind == proto.ChatKindTool && it.Tool != nil {
				text = it.Tool.Title
			}
			low := strings.ToLower(text)
			all := true
			for _, w := range words {
				if !strings.Contains(low, w) {
					all = false
					break
				}
			}
			if !all {
				continue
			}
			if len(res.Hits) >= limit {
				res.More = true
				return res
			}
			if pane == "" {
				pane = h.openPane(key)
			}
			res.Hits = append(res.Hits, proto.ChatSearchHit{Chat: key, Pane: pane, Agent: agent, Session: session, Name: e.Name, Cwd: e.Cwd,
				Turn: it.Turn, Item: it.ID, Kind: it.Kind, Text: snippet(text, words[0]), Time: it.Time})
		}
	}
	return res
}

// journalItems is a journal's items as they stand: each its newest
// version, in the order they first came.
func journalItems(path string) []proto.ChatItem {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var order []string
	items := map[string]proto.ChatItem{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		var l struct {
			Item *proto.ChatItem `json:"item"`
		}
		if json.Unmarshal(sc.Bytes(), &l) != nil || l.Item == nil {
			continue
		}
		if _, ok := items[l.Item.ID]; !ok {
			order = append(order, l.Item.ID)
		}
		items[l.Item.ID] = *l.Item
	}
	out := make([]proto.ChatItem, 0, len(order))
	for _, id := range order {
		out = append(out, items[id])
	}
	return out
}

// snippet is the words around the first of word in text, on one line, at
// most chatSearchSnippet characters and a mark either side where cut.
func snippet(text, word string) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= chatSearchSnippet {
		return text
	}
	r := []rune(text)
	lr := []rune(strings.ToLower(text))
	pos := 0
	if i := strings.Index(string(lr), word); i >= 0 {
		pos = utf8.RuneCountInString(string(lr)[:i])
	}
	start := max(pos-chatSearchSnippet/3, 0)
	end := min(start+chatSearchSnippet, len(r))
	s := string(r[start:end])
	if start > 0 {
		s = "…" + s
	}
	if end < len(r) {
		s += "…"
	}
	return s
}

// chatTitleMax is how long a chat's title from its first message may be.
const chatTitleMax = 48

// chatTitle is what a chat is called by its first message: its first line,
// cut at a word; "" for a slash command or nothing.
func chatTitle(text string) string {
	line := ""
	for _, l := range strings.Split(text, "\n") {
		if l = strings.Join(strings.Fields(l), " "); l != "" {
			line = l
			break
		}
	}
	if line == "" || strings.HasPrefix(line, "/") {
		return ""
	}
	if utf8.RuneCountInString(line) <= chatTitleMax {
		return line
	}
	r := []rune(line)[:chatTitleMax]
	cut := string(r)
	if i := strings.LastIndex(cut, " "); i > chatTitleMax/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:") + "…"
}

// firstChatTitle is the title the first message of items gives, steers
// and slash commands passed over.
func firstChatTitle(items []proto.ChatItem) string {
	for _, it := range items {
		if it.Kind != proto.ChatKindUser || it.Turn < 1 || it.Meta["steer"] != "" || it.Meta["rewound"] != "" {
			continue
		}
		if t := chatTitle(it.Text); t != "" {
			return t
		}
	}
	return ""
}

// titleChat gives pane id's chat its title, when it has none yet, and says
// so to the clients.
func (s *Server) titleChat(id, title string) {
	if title == "" {
		return
	}
	e, perr := s.get(id)
	if perr != nil {
		return
	}
	e.mu.Lock()
	if e.chatTitle != "" {
		e.mu.Unlock()
		return
	}
	e.chatTitle = title
	e.mu.Unlock()
	s.broadcast(proto.EventPaneUpdated, e.info())
}
