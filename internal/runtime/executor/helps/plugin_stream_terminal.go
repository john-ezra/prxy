package helps

import (
	"bytes"

	"github.com/MoeForge/moego/ojson"
)

// ObservePluginExecutorTerminalChunk detects terminal SSE/JSON events across split
// chunk boundaries for plugin executor stream accounting.
func ObservePluginExecutorTerminalChunk(payload []byte, lineBuf *[]byte) bool {
	if len(payload) == 0 {
		return false
	}
	if lineBuf == nil || (len(*lineBuf) == 0 && payload[len(payload)-1] == '\n') {
		return IsPluginExecutorTerminalChunk(payload)
	}
	*lineBuf = append(*lineBuf, payload...)
	for {
		idx := bytes.IndexByte(*lineBuf, '\n')
		if idx < 0 {
			break
		}
		line := (*lineBuf)[:idx+1]
		*lineBuf = (*lineBuf)[idx+1:]
		if IsPluginExecutorTerminalChunk(line) {
			return true
		}
	}
	if len(*lineBuf) > 0 {
		if jsonBytes := ExtractStreamJSONPayload(*lineBuf); len(jsonBytes) > 0 && ojson.ValidBytes(jsonBytes) {
			matched := IsPluginExecutorTerminalChunk(*lineBuf)
			*lineBuf = nil
			return matched
		}
		const maxTerminalLineBuf = 1 << 20
		if len(*lineBuf) > maxTerminalLineBuf {
			*lineBuf = nil
		}
	}
	return false
}

// IsPluginExecutorTerminalChunk reports whether chunk carries a terminal streaming event
func IsPluginExecutorTerminalChunk(chunk []byte) bool {
	var fieldsBuf [1]ojson.Result
	remaining := chunk
	for len(remaining) > 0 {
		var line []byte
		if idx := bytes.IndexByte(remaining, '\n'); idx >= 0 {
			line = remaining[:idx]
			remaining = remaining[idx+1:]
		} else {
			line = remaining
			remaining = nil
		}
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}
		if bytes.Equal(trimmed, []byte("data: [DONE]")) || bytes.Equal(trimmed, []byte("[DONE]")) {
			return true
		}
		payload := JSONPayload(trimmed)
		if len(payload) == 0 {
			continue
		}
		fields := ojson.GetManyBytesNoCopy(
			fieldsBuf[:0],
			payload,
			"type",
		)
		switch fields[0].String() {
		case "response.completed", "response.incomplete", "response.done", "message_stop":
			return true
		}
	}
	return false
}
