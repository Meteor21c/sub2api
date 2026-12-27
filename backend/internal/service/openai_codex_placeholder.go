package service

import (
	"bufio"
	"bytes"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Some compatible providers wrap a function call in a synthetic msg_ft_
// assistant message containing exactly one space. Never trim arbitrary deltas:
// whitespace in prose, code, arguments and even real assistant messages matters.
func codexPlaceholderClient(c *gin.Context, a *Account) bool {
	return a != nil && a.IsOpenAI() && c != nil && c.Request != nil &&
		openai.IsCodexOfficialClientByHeaders(c.GetHeader("User-Agent"), c.GetHeader("originator"))
}

func codexPlaceholderItem(item gjson.Result, added bool) bool {
	if !strings.HasPrefix(item.Get("id").Str, "msg_ft_") || item.Get("type").Str != "message" ||
		item.Get("role").Str != "assistant" || item.Get("phase").Type != gjson.Null || item.Get("refusal").Exists() {
		return false
	}
	content := item.Get("content")
	if !content.IsArray() {
		return false
	}
	if added && content.Get("#").Int() == 0 {
		return true
	}
	return content.Get("#").Int() == 1 && codexPlaceholderPart(content.Get("0"), added) &&
		(added || item.Get("status").Str == "completed")
}

func codexPlaceholderPart(p gjson.Result, added bool) bool {
	text := p.Get("text")
	return p.Get("type").Str == "output_text" && text.Type == gjson.String &&
		(text.Str == " " || (added && text.Str == "")) && !p.Get("refusal").Exists() &&
		p.Get("annotations.#").Int() == 0 && p.Get("logprobs.#").Int() == 0
}

// Only touch a completed output array, never the input transcript or usage.
// A stream's terminal must agree with the item lifecycles already delivered.
func stripCodexPlaceholders(body []byte, path string, dropped map[string]bool) []byte {
	if !bytes.Contains(body, []byte("msg_ft_")) {
		return body
	}
	output := gjson.GetBytes(body, path)
	if !output.IsArray() {
		return body
	}
	var kept []string
	hasCall, changed := false, false
	output.ForEach(func(_, item gjson.Result) bool {
		switch item.Get("type").Str {
		case "function_call", "custom_tool_call":
			hasCall = true
		case "message":
			if (dropped == nil || dropped[item.Get("id").Str]) && codexPlaceholderItem(item, false) {
				changed = true
				return true
			}
		}
		kept = append(kept, item.Raw)
		return true
	})
	if !changed || (dropped == nil && !hasCall) {
		return body
	}
	if out, err := sjson.SetRawBytes(body, path, []byte("["+strings.Join(kept, ",")+"]")); err == nil {
		return out
	}
	return body
}

func stripCodexResponsePlaceholders(c *gin.Context, a *Account, body []byte) []byte {
	if !codexPlaceholderClient(c, a) || !bytes.Contains(body, []byte("msg_ft_")) || gjson.GetBytes(body, "status").Str != "completed" {
		return body
	}
	return stripCodexPlaceholders(body, "output", nil)
}

type openAIResponseLineScanner interface {
	Scan() bool
	Text() string
	Err() error
}

func newOpenAIResponseLineScanner(c *gin.Context, a *Account, scanner *bufio.Scanner) openAIResponseLineScanner {
	source := newOpenAISSEJSONDocumentScanner(scanner)
	if !codexPlaceholderClient(c, a) {
		return source
	}
	return &codexPlaceholderScanner{openAIResponseLineScanner: source}
}

// Buffer only a short, contiguous candidate lifecycle. Unknown events, real
// text, interleaving, incomplete streams and oversized candidates fail open.
type codexPlaceholderScanner struct {
	openAIResponseLineScanner
	held, ready []string
	current, id string
	size        int
	sawDelta    bool
	dropped     map[string]bool
}

func (s *codexPlaceholderScanner) Text() string { return s.current }

func (s *codexPlaceholderScanner) Scan() bool {
	for len(s.ready) == 0 {
		if !s.openAIResponseLineScanner.Scan() {
			if len(s.held) == 0 {
				return false
			}
			s.flush()
			break
		}
		line := s.openAIResponseLineScanner.Text()
		if s.id == "" && len(s.held) == 0 && !strings.Contains(line, "msg_ft_") && !strings.HasPrefix(line, "event:") {
			s.current = line
			return true
		}
		s.held = append(s.held, line)
		s.size += len(line)
		// The final response can be much larger than the candidate lifecycle.
		// Remove only the items already suppressed, even at the candidate cap.
		if len(s.dropped) > 0 && strings.Contains(line, "msg_ft_") {
			if data, ok := extractOpenAISSEDataLine(line); ok {
				switch gjson.Get(data, "type").Str {
				case "response.completed", "response.done":
					if gjson.Valid(data) {
						clean := stripCodexPlaceholders([]byte(data), "response.output", s.dropped)
						if string(clean) != data {
							s.held[len(s.held)-1] = "data: " + string(clean)
						}
					}
					s.flush()
					continue
				}
			}
		}
		if len(s.held) > 32 || s.size > 16<<10 || len(s.dropped) >= 64 {
			s.flush()
			continue
		}
		if event, ok := extractOpenAISSEEventLine(line); ok && (s.id != "" || event == "response.output_item.added" || event == "response.output_item.done") {
			continue
		}
		if line == "" && s.id != "" {
			continue
		}
		data, ok := extractOpenAISSEDataLine(line)
		if !ok || !strings.Contains(data, "msg_ft_") || !gjson.Valid(data) {
			s.flush()
			continue
		}
		root := gjson.Parse(data)
		event := root.Get("type").Str
		item := root.Get("item")
		switch event {
		case "response.output_item.added":
			if s.id == "" && codexPlaceholderItem(item, true) {
				s.id = item.Get("id").Str
				s.sawDelta = false
				continue
			}
		case "response.output_item.done":
			if s.id != "" && item.Get("id").Str == s.id && codexPlaceholderItem(item, false) {
				if s.dropped == nil {
					s.dropped = map[string]bool{}
				}
				s.dropped[s.id] = true
				s.held, s.id, s.size = nil, "", 0
				continue
			}
		case "response.content_part.added", "response.content_part.done":
			if s.id != "" && root.Get("item_id").Str == s.id && codexPlaceholderPart(root.Get("part"), event == "response.content_part.added") {
				continue
			}
		case "response.output_text.delta", "response.output_text.done":
			field := "delta"
			if event == "response.output_text.done" {
				field = "text"
			} else if s.sawDelta {
				break
			} else {
				s.sawDelta = true
			}
			if s.id != "" && root.Get("item_id").Str == s.id && root.Get(field).Str == " " && root.Get("logprobs.#").Int() == 0 {
				continue
			}
		}
		s.flush()
	}
	s.current = s.ready[0]
	s.ready[0] = ""
	s.ready = s.ready[1:]
	return true
}

func (s *codexPlaceholderScanner) flush() {
	s.ready, s.held, s.id, s.size = s.held, nil, "", 0
}
