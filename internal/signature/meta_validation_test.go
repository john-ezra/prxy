package signature

import (
	"github.com/MoeForge/moego/base64"
)

// testMetaReasoningSignature builds a synthetic Meta Muse envelope with the
// observed fixed header and a power-of-two payload bucket. The body bytes are
// deterministic filler; recognition is a transport-shape check, so no real
// captured value is needed (or permitted) here.
func testMetaReasoningSignature(payloadLen int) string {
	return base64.RawURLEncoding.EncodeToString(testMetaReasoningSignatureBytes(payloadLen, nil))
}

func testMetaReasoningSignatureBytes(payloadLen int, mutate func([]byte)) []byte {
	decoded := make([]byte, metaReasoningSignatureOverheadLen+payloadLen)
	copy(decoded, metaReasoningSignatureHeader)
	for i := len(metaReasoningSignatureHeader); i < len(decoded); i++ {
		decoded[i] = byte(i*31 + 7)
	}
	if mutate != nil {
		mutate(decoded)
	}
	return decoded
}
