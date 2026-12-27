package service

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCodexPlaceholderFilterPreservesToolAndUsage(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	a := &Account{Platform: PlatformOpenAI}
	scan := func(raw string) string {
		rd := newOpenAIResponseLineScanner(c, a, bufio.NewScanner(strings.NewReader(raw)))
		var out strings.Builder
		for rd.Scan() {
			_, err := out.WriteString(rd.Text())
			require.NoError(t, err)
			require.NoError(t, out.WriteByte('\n'))
		}
		require.NoError(t, rd.Err())
		return out.String()
	}
	added := `{"id":"msg_ft_12","type":"message","role":"assistant","content":[],"status":"in_progress"}`
	done := `{"id":"msg_ft_12","type":"message","role":"assistant","content":[{"type":"output_text","text":" ","annotations":[]}],"status":"completed"}`
	tool := `{"id":"fc_123","type":"function_call","name":"exec","arguments":"{\"text\":\"  \"}","call_id":"call_123"}`
	resp := `{"status":"completed","output":[` + done + `,` + tool + `],"usage":{"input_tokens":100,"output_tokens":3}}`
	frame := func(kind, fields string) string {
		return "event: " + kind + "\ndata: {\"type\":\"" + kind + "\"," + fields + "}\n\n"
	}
	start := frame("response.output_item.added", `"output_index":0,"item":`+added)
	delta := frame("response.output_text.delta", `"item_id":"msg_ft_12","delta":" "`)
	end := frame("response.output_item.done", `"output_index":0,"item":`+done)
	call := frame("response.output_item.done", `"output_index":1,"item":`+tool)
	terminal := frame("response.completed", `"response":`+resp)
	raw := start + delta + end + call + terminal
	require.Equal(t, raw, scan(raw), "other consumers are unaffected")
	c.Request.Header.Set("User-Agent", "codex_cli_rs/0.100.0")
	out := scan(raw)
	require.NotContains(t, out, "msg_ft_12")
	require.Contains(t, out, call)
	require.Contains(t, out, `"usage":{"input_tokens":100,"output_tokens":3}`)
	require.Contains(t, out, `"output":[`+tool+`]`)
	largeTerminal := strings.Replace(terminal, `"status":"completed"`, `"metadata":{"padding":"`+strings.Repeat("a", 20000)+`"},"status":"completed"`, 1)
	largeOut := scan(start + delta + end + call + largeTerminal)
	require.NotContains(t, largeOut, "msg_ft_12")
	require.Contains(t, largeOut, `"output":[`+tool+`]`)
	filtered := stripCodexResponsePlaceholders(c, a, []byte(resp))
	require.Equal(t, tool, gjson.GetBytes(filtered, "output.0").Raw)
	require.Equal(t, gjson.Get(resp, "usage").Raw, gjson.GetBytes(filtered, "usage").Raw)
	for _, unchanged := range []string{
		start + delta,
		start + delta + delta + end + call + terminal,
		start + delta + call + end,
		start + strings.Replace(delta, `"delta":" "`, `"delta":"  code"`, 1) + end,
		start + strings.Replace(delta, `"delta":" "`, `"delta":"`+strings.Repeat("a", 20000)+`"`, 1) + end,
		strings.ReplaceAll(raw, "msg_ft_", "msg_"),
		strings.ReplaceAll(raw, `"annotations":[]`, `"annotations":[{"type":"citation"}]`),
		strings.ReplaceAll(raw, `"text":" "`, `"text":"\n"`),
		strings.ReplaceAll(raw, `"role":"assistant"`, `"role":"user"`),
	} {
		require.Equal(t, unchanged, scan(unchanged))
	}
}
