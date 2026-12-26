package signature

import (
	"math"
	"unicode/utf8"
)

// grokEncryptedContentCharSet is the unpadded standard base64 alphabet.
var grokEncryptedContentCharSet = base64AlphabetSet("+/")

// firstInvalidGrokEncryptedContentChar scans bytes against a lookup table rather
// than ranging over runes. Every legal character is ASCII, so rune iteration only
// adds cost, and the table removes the branch mispredictions that dominated this
// scan on multi-kilobyte payloads. The offending rune is decoded once, for the
// error message, so multi-byte input is still reported accurately.
func firstInvalidGrokEncryptedContentChar(sig string) (int, rune, bool) {
	for index := 0; index < len(sig); index++ {
		if !grokEncryptedContentCharSet[sig[index]] {
			r, _ := utf8.DecodeRuneInString(sig[index:])
			return index, r, true
		}
	}
	return 0, 0, false
}

func byteEntropyRatio(buf []byte) float64 {
	if len(buf) == 0 {
		return 0
	}
	var counts [256]int
	for _, b := range buf {
		counts[b]++
	}
	n := float64(len(buf))
	entropy := 0.0
	for _, count := range counts {
		if count == 0 {
			continue
		}
		p := float64(count) / n
		entropy -= p * math.Log2(p)
	}
	maxSymbols := len(buf)
	if maxSymbols > 256 {
		maxSymbols = 256
	}
	if maxSymbols <= 1 {
		return 0
	}
	return entropy / math.Log2(float64(maxSymbols))
}
