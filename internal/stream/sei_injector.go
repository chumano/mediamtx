package stream

import (
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	mch264 "github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	mch265 "github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
	"github.com/bluenviron/mediamtx/internal/unit"
)

// seiInjector inserts a user_data_unregistered SEI (payloadType=5) before the
// first VCL NALU in each H.264/H.265 access unit.
// For other formats it returns the payload unchanged.
type seiInjector func(forma format.Format, payload unit.Payload, pts int64) unit.Payload

func appendSEISize(dst []byte, size int) []byte {
	for size >= 255 {
		dst = append(dst, 0xFF)
		size -= 255
	}
	return append(dst, byte(size))
}

func buildH264SEINalu(uuid [16]byte, extra []byte) []byte {
	payload := make([]byte, 0, 16+len(extra))
	payload = append(payload, uuid[:]...)
	payload = append(payload, extra...)

	nalu := make([]byte, 0, 4+len(payload))
	nalu = append(nalu, byte(mch264.NALUTypeSEI)) // 0x06
	nalu = append(nalu, 0x05)                      // payloadType: user_data_unregistered
	nalu = appendSEISize(nalu, len(payload))
	nalu = append(nalu, payload...)
	nalu = append(nalu, 0x80) // RBSP trailing bits
	return nalu
}

func buildH265SEINalu(uuid [16]byte, extra []byte) []byte {
	payload := make([]byte, 0, 16+len(extra))
	payload = append(payload, uuid[:]...)
	payload = append(payload, extra...)

	// PREFIX_SEI_NUT=39: byte0=(39<<1)=0x4E, byte1=layer_id(0)|temporal_id_plus1(1)=0x01
	nalu := make([]byte, 0, 5+len(payload))
	nalu = append(nalu, 0x4E, 0x01)
	nalu = append(nalu, 0x05) // payloadType: user_data_unregistered
	nalu = appendSEISize(nalu, len(payload))
	nalu = append(nalu, payload...)
	nalu = append(nalu, 0x80) // RBSP trailing bits
	return nalu
}

func seiInsertBeforeFirstVCL(nalus [][]byte, sei []byte, isVCL func([]byte) bool) [][]byte {
	idx := len(nalus)
	for i, nalu := range nalus {
		if isVCL(nalu) {
			idx = i
			break
		}
	}
	out := make([][]byte, 0, len(nalus)+1)
	out = append(out, nalus[:idx]...)
	out = append(out, sei)
	out = append(out, nalus[idx:]...)
	return out
}

func seiIsH264VCL(nalu []byte) bool {
	if len(nalu) == 0 {
		return false
	}
	switch mch264.NALUType(nalu[0] & 0x1F) {
	case mch264.NALUTypeNonIDR,
		mch264.NALUTypeDataPartitionA, mch264.NALUTypeDataPartitionB, mch264.NALUTypeDataPartitionC,
		mch264.NALUTypeIDR,
		mch264.NALUTypeSliceLayerWithoutPartitioning,
		mch264.NALUTypeSliceExtension:
		return true
	}
	return false
}

func seiIsH265VCL(nalu []byte) bool {
	if len(nalu) < 2 {
		return false
	}
	return mch265.NALUType((nalu[0]>>1)&0x3F) <= 31
}

// newSEIInjector builds an injector with a fixed namespace UUID and a
// pluggable SEIDataProvider that supplies the per-frame payload bytes.
func newSEIInjector(uuid [16]byte, provider SEIDataProvider) seiInjector {
	return func(forma format.Format, payload unit.Payload, pts int64) unit.Payload {
		extra := provider.Data(pts)

		switch forma.(type) {
		case *format.H264:
			au := [][]byte(payload.(unit.PayloadH264))
			if len(au) == 0 {
				return payload
			}
			sei := buildH264SEINalu(uuid, extra)
			return unit.PayloadH264(seiInsertBeforeFirstVCL(au, sei, seiIsH264VCL))

		case *format.H265:
			au := [][]byte(payload.(unit.PayloadH265))
			if len(au) == 0 {
				return payload
			}
			sei := buildH265SEINalu(uuid, extra)
			return unit.PayloadH265(seiInsertBeforeFirstVCL(au, sei, seiIsH265VCL))
		}
		return payload
	}
}
