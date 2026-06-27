package stream

import (
	"crypto/rand"
	"encoding/binary"

	"github.com/bluenviron/mediamtx/internal/conf"
)

// SEIDataProvider generates the per-frame payload bytes that are appended
// after the fixed namespace UUID inside user_data_unregistered SEI messages.
// Implement this interface to inject custom data into every access unit.
type SEIDataProvider interface {
	// Data is called once per access unit and returns the bytes to embed.
	// pts is the presentation timestamp in the format's clock-rate units.
	Data(pts int64) []byte
}

// ─── pts provider (default) ──────────────────────────────────────────────────

// PTSDataProvider embeds the access-unit PTS as 8 big-endian bytes.
// Useful for end-to-end latency measurement.
type PTSDataProvider struct{}

func (p *PTSDataProvider) Data(pts int64) []byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(pts))
	return b[:]
}

// ─── random UUID provider ─────────────────────────────────────────────────────

// RandomUUIDDataProvider generates a fresh RFC 4122 v4 UUID for every frame.
// Downstream consumers can use this as a unique per-frame identifier.
type RandomUUIDDataProvider struct{}

func (p *RandomUUIDDataProvider) Data(_ int64) []byte {
	var id [16]byte
	rand.Read(id[:]) //nolint:errcheck
	id[6] = (id[6] & 0x0F) | 0x40 // version 4
	id[8] = (id[8] & 0x3F) | 0x80 // variant RFC 4122
	return id[:]
}

// ─── JSON provider ────────────────────────────────────────────────────────────

// JSONDataProvider embeds a static UTF-8 string (typically JSON) in every frame.
// The bytes are pre-computed once at creation time.
type JSONDataProvider struct {
	data []byte
}

func NewJSONDataProvider(jsonStr string) *JSONDataProvider {
	return &JSONDataProvider{data: []byte(jsonStr)}
}

func (p *JSONDataProvider) Data(_ int64) []byte {
	return p.data
}

// ─── factory ─────────────────────────────────────────────────────────────────

// NewSEIDataProvider builds the right SEIDataProvider from a SEIInjectConf.
func NewSEIDataProvider(c *conf.SEIInjectConf) SEIDataProvider {
	switch c.DataType {
	case conf.SEIDataTypeRandomUUID:
		return &RandomUUIDDataProvider{}
	case conf.SEIDataTypeJSON:
		return NewJSONDataProvider(c.JSONData)
	default: // SEIDataTypePTS
		return &PTSDataProvider{}
	}
}
