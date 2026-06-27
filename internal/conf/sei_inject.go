package conf

import (
	"fmt"

	"github.com/bluenviron/mediamtx/internal/conf/jsonwrapper"
	"github.com/google/uuid"
)

// SEIDataType selects what bytes are appended after the namespace UUID
// inside each user_data_unregistered SEI message.
type SEIDataType string

// SEI data type values.
const (
	// SEIDataTypePTS encodes the access-unit PTS as 8 big-endian bytes.
	// Useful for latency measurement. This is the default.
	SEIDataTypePTS SEIDataType = "pts"

	// SEIDataTypeRandomUUID generates a fresh RFC 4122 v4 UUID (16 bytes)
	// for every access unit. Useful for per-frame deduplication or tracking.
	SEIDataTypeRandomUUID SEIDataType = "randomUUID"

	// SEIDataTypeJSON appends the UTF-8 bytes of the JsonData field verbatim.
	// Useful for embedding static metadata (camera ID, location, …).
	SEIDataTypeJSON SEIDataType = "json"
)

// UnmarshalJSON implements json.Unmarshaler.
func (d *SEIDataType) UnmarshalJSON(b []byte) error {
	type alias SEIDataType
	if err := jsonwrapper.Unmarshal(b, (*alias)(d)); err != nil {
		return err
	}
	switch *d {
	case SEIDataTypePTS, SEIDataTypeRandomUUID, SEIDataTypeJSON:
	default:
		return fmt.Errorf("invalid seiInject.dataType '%s'", *d)
	}
	return nil
}

// UnmarshalEnv implements env.Unmarshaler.
func (d *SEIDataType) UnmarshalEnv(_ string, v string) error {
	return d.UnmarshalJSON([]byte(`"` + v + `"`))
}

// SEIInjectConf configures per-path H.264/H.265 SEI injection.
// Each access unit receives one user_data_unregistered SEI (payloadType=5)
// immediately before the first VCL NAL unit, without re-encoding.
//
// YAML example:
//
//	paths:
//	  mystream:
//	    seiInject:
//	      enabled: true
//	      uuid: "6d656469-616d-7478-8000-000000000001"
//	      dataType: json
//	      jsonData: '{"source":"cam1","location":"lobby"}'
type SEIInjectConf struct {
	// Enabled activates SEI injection for this path.
	Enabled bool `json:"enabled"`

	// UUID is the fixed 16-byte namespace UUID (RFC 4122, with or without dashes)
	// that identifies the SEI source. All consumers can filter on this UUID to
	// distinguish mediamtx SEIs from those added by the encoder.
	// Default: "6d656469-616d-7478-8000-000000000001"
	UUID string `json:"uuid"`

	// DataType controls the payload bytes appended after the UUID.
	// Valid values: "pts" (default), "randomUUID", "json".
	DataType SEIDataType `json:"dataType"`

	// JSONData is the JSON string to embed when DataType is "json".
	// Must be valid UTF-8; it is NOT validated as JSON so any byte sequence works.
	JSONData string `json:"jsonData"`
}

// defaultSEIUUID is embedded in every SEI to mark it as coming from mediamtx.
// Spelling: "mediamtx" in ASCII padded to 16 bytes.
const defaultSEIUUID = "6d656469-616d-7478-8000-000000000001"

func (c *SEIInjectConf) fillDefaults() {
	if c.UUID == "" {
		c.UUID = defaultSEIUUID
	}
	if c.DataType == "" {
		c.DataType = SEIDataTypePTS
	}
}

// Validate checks the conf and returns the parsed UUID bytes.
func (c *SEIInjectConf) Validate() ([16]byte, error) {
	c.fillDefaults()

	parsed, err := uuid.Parse(c.UUID)
	if err != nil {
		return [16]byte{}, fmt.Errorf("seiInject.uuid: %w", err)
	}

	switch c.DataType {
	case SEIDataTypePTS, SEIDataTypeRandomUUID, SEIDataTypeJSON:
	default:
		return [16]byte{}, fmt.Errorf("seiInject.dataType: unknown value '%s'", c.DataType)
	}

	if c.DataType == SEIDataTypeJSON && c.JSONData == "" {
		return [16]byte{}, fmt.Errorf("seiInject.jsonData: must not be empty when dataType is 'json'")
	}

	return [16]byte(parsed), nil
}
