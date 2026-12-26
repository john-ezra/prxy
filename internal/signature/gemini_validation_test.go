package signature

import (
	"github.com/MoeForge/moego/base64"

	"google.golang.org/protobuf/encoding/protowire"
)

func testGeminiThoughtSignature(payload []byte) string {
	return base64.StdEncoding.EncodeToString(payload)
}

func testGemini3ThoughtSignature(payload []byte) string {
	var inner []byte
	inner = protowire.AppendTag(inner, 1, protowire.BytesType)
	inner = protowire.AppendBytes(inner, payload)

	var outer []byte
	outer = protowire.AppendTag(outer, 2, protowire.BytesType)
	outer = protowire.AppendBytes(outer, inner)
	return testGeminiThoughtSignature(outer)
}

// testGeminiBareTinkSignature builds a synthetic Vertex-style bare-Tink
// signature: one TINK prefix byte, a four-byte big-endian key id, then filler
// ciphertext up to total length n. The shape mirrors the 2026-10-26 Vertex
// captures without embedding any real provider payload.
func testGeminiBareTinkSignature(n int) string {
	if n < geminiBareTinkMinLen {
		n = geminiBareTinkMinLen
	}
	payload := []byte{0x01, 0x8f, 0x3d, 0x6b, 0x5f}
	for len(payload) < n {
		payload = append(payload, byte(0xA0+len(payload)%0x20))
	}
	return testGeminiThoughtSignature(payload)
}
