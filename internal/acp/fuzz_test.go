package acp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"
)

type noopFuzzHandler struct{}

func (noopFuzzHandler) Notified(string, json.RawMessage) {}
func (noopFuzzHandler) Requested(context.Context, string, json.RawMessage) (any, error) {
	return map[string]any{"ok": true}, nil
}

// FuzzACPConnRead feeds arbitrary JSON-RPC 2.0 / malformed / binary streams
// through Conn's reader loop and ensures it never panics or hangs on EOF.
func FuzzACPConnRead(f *testing.F) {
	f.Add([]byte(`{"jsonrpc":"2.0","method":"session/update","params":{"kind":"delta","text":"hi"}}` + "\n"))
	f.Add([]byte(`{"jsonrpc":"2.0","id":1,"result":{"ok":true}}` + "\n"))
	f.Add([]byte(`{"jsonrpc":"2.0","id":"req-1","method":"fs/read_text_file","params":{"path":"a.go"}}` + "\n"))
	f.Add([]byte(`{"jsonrpc":"2.0","id":2,"error":{"code":-32601,"message":"not found"}}` + "\n"))
	f.Add([]byte("not json\n\n{}\n{\"jsonrpc\":\"2.0\",\"id\":null}\n"))
	f.Add([]byte{0xff, 0xfe, 0x00, '\n', '{', '}'})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256<<10 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		c := Connect(ctx, bytes.NewReader(data), io.Discard, noopFuzzHandler{}, func(string) {})
		select {
		case <-c.Done():
		case <-ctx.Done():
			t.Fatal("ACP conn did not finish after EOF")
		}
	})
}
