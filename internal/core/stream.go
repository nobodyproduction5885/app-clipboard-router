package core

import (
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"strings"
	"sync"
	"unicode/utf8"
)

// CaptureWriter drains ALL bytes so a full output buffer never deadlocks a child.
// Only a bounded prefix is retained; the digest covers the entire raw stream.
type CaptureWriter struct {
	mu     sync.Mutex
	prefix []byte
	count  uint64
	hash   hash.Hash
	limit  int
}

func NewCaptureWriter(limit int) *CaptureWriter {
	if limit < 1 || limit > MaxStreamBytes {
		limit = MaxStreamBytes
	}
	return &CaptureWriter{limit: limit, hash: sha256.New()}
}
func (w *CaptureWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	w.count += uint64(n)
	_, _ = w.hash.Write(p)
	left := w.limit - len(w.prefix)
	if left > 0 {
		w.prefix = append(w.prefix, p[:min(left, len(p))]...)
	}
	return n, nil
}
func (w *CaptureWriter) Snapshot() Stream {
	w.mu.Lock()
	defer w.mu.Unlock()
	text := strings.ToValidUTF8(string(w.prefix), "\uFFFD")
	text = strings.Map(func(r rune) rune {
		if (r < 32 && r != '\n' && r != '\r' && r != '\t') || r == 127 {
			return '\uFFFD'
		}
		return r
	}, text)
	truncated := w.count > uint64(len(w.prefix))
	if len(text) > w.limit {
		n := w.limit
		for n > 0 && !utf8.RuneStart(text[n]) {
			n--
		}
		text = text[:n]
		truncated = true
	}
	return Stream{Text: text, Bytes: w.count, SHA256: hex.EncodeToString(w.hash.Sum(nil)), Truncated: truncated}
}
