// SEI injection tool: inserts user_data_unregistered SEI (payloadType=5) into
// H.264 and H.265 Annex-B bitstreams without re-encoding, then verifies.
package main

import (
	"encoding/hex"
	"fmt"
	"log"

	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	"github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
)

// appendSEISize encodes a variable-length SEI payload size field.
func appendSEISize(dst []byte, size int) []byte {
	for size >= 255 {
		dst = append(dst, 0xFF)
		size -= 255
	}
	return append(dst, byte(size))
}

// buildH264SEINalu builds an H.264 SEI NALU (nal_unit_type=6) containing a
// single user_data_unregistered message (payloadType=5) with the given UUID
// and optional extra bytes. The result is a raw NALU without a start code.
func buildH264SEINalu(uuid [16]byte, extra []byte) []byte {
	payload := make([]byte, 0, 16+len(extra))
	payload = append(payload, uuid[:]...)
	payload = append(payload, extra...)

	nalu := []byte{byte(h264.NALUTypeSEI)} // 0x06
	nalu = append(nalu, 0x05)              // payloadType: user_data_unregistered
	nalu = appendSEISize(nalu, len(payload))
	nalu = append(nalu, payload...)
	nalu = append(nalu, 0x80) // RBSP trailing bits
	return nalu
}

// buildH265SEINalu builds an H.265 PREFIX_SEI_NUT NALU (nal_unit_type=39)
// with user_data_unregistered (payloadType=5).
// H.265 NAL header: forbidden(1) | nal_unit_type(6) | nuh_layer_id(6) | nuh_temporal_id_plus1(3)
// For nal_unit_type=39, layer_id=0, temporal_id_plus1=1:
//
//	byte0 = (39 << 1) = 0x4E,  byte1 = 0x01
func buildH265SEINalu(uuid [16]byte, extra []byte) []byte {
	payload := make([]byte, 0, 16+len(extra))
	payload = append(payload, uuid[:]...)
	payload = append(payload, extra...)

	nalu := []byte{0x4E, 0x01}       // PREFIX_SEI_NUT header
	nalu = append(nalu, 0x05)        // payloadType: user_data_unregistered
	nalu = appendSEISize(nalu, len(payload))
	nalu = append(nalu, payload...)
	nalu = append(nalu, 0x80) // RBSP trailing bits
	return nalu
}

// isH264VCL returns true if the NALU is a VCL unit (slice) in H.264.
func isH264VCL(nalu []byte) bool {
	if len(nalu) == 0 {
		return false
	}
	switch h264.NALUType(nalu[0] & 0x1F) {
	case h264.NALUTypeNonIDR,
		h264.NALUTypeDataPartitionA, h264.NALUTypeDataPartitionB, h264.NALUTypeDataPartitionC,
		h264.NALUTypeIDR,
		h264.NALUTypeSliceLayerWithoutPartitioning,
		h264.NALUTypeSliceExtension:
		return true
	}
	return false
}

// isH265VCL returns true if the NALU is a VCL unit (nal_unit_type 0–31) in H.265.
func isH265VCL(nalu []byte) bool {
	if len(nalu) < 2 {
		return false
	}
	return h265.NALUType((nalu[0]>>1)&0x3F) <= 31
}

// injectSEIH264 inserts a user_data_unregistered SEI before the first VCL
// NALU in the access unit. If no VCL is found, SEI is appended at the end.
func injectSEIH264(nalus [][]byte, uuid [16]byte, extra []byte) [][]byte {
	seiNalu := buildH264SEINalu(uuid, extra)
	return insertBeforeFirstVCL(nalus, seiNalu, isH264VCL)
}

// injectSEIH265 inserts a PREFIX_SEI before the first VCL NALU in the access unit.
func injectSEIH265(nalus [][]byte, uuid [16]byte, extra []byte) [][]byte {
	seiNalu := buildH265SEINalu(uuid, extra)
	return insertBeforeFirstVCL(nalus, seiNalu, isH265VCL)
}

func insertBeforeFirstVCL(nalus [][]byte, sei []byte, isVCL func([]byte) bool) [][]byte {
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

// parseSEIBody walks an SEI NALU body (starting after the NAL header byte(s))
// and prints each SEI message found.
func parseSEIBody(body []byte) {
	pos := 0
	for pos < len(body) {
		if body[pos] == 0x80 { // RBSP trailing bits
			break
		}

		// payloadType
		payloadType := 0
		for pos < len(body) && body[pos] == 0xFF {
			payloadType += 255
			pos++
		}
		if pos >= len(body) {
			break
		}
		payloadType += int(body[pos])
		pos++

		// payloadSize
		payloadSize := 0
		for pos < len(body) && body[pos] == 0xFF {
			payloadSize += 255
			pos++
		}
		if pos >= len(body) {
			break
		}
		payloadSize += int(body[pos])
		pos++

		if pos+payloadSize > len(body) {
			fmt.Printf("    [truncated payload]\n")
			break
		}
		payload := body[pos : pos+payloadSize]
		pos += payloadSize

		if payloadType == 5 && len(payload) >= 16 {
			uuid := payload[:16]
			extraLen := len(payload) - 16
			fmt.Printf("    payloadType=5 user_data_unregistered  UUID=%s  extra_bytes=%d\n",
				hex.EncodeToString(uuid), extraLen)
		} else {
			fmt.Printf("    payloadType=%d  size=%d\n", payloadType, payloadSize)
		}
	}
}

// ─── H.264 demo ──────────────────────────────────────────────────────────────

func demoH264() {
	fmt.Println("═══════════════════════════════")
	fmt.Println(" H.264 SEI Injection Demo")
	fmt.Println("═══════════════════════════════")

	// Minimal synthetic access unit: SPS, PPS, IDR slice (raw NALUs, no start codes)
	sps := []byte{0x67, 0x42, 0xC0, 0x1F, 0xDA, 0x01, 0x40, 0x16, 0xEC} // type 7
	pps := []byte{0x68, 0xCE, 0x38, 0x80}                                 // type 8
	idr := []byte{0x65, 0x88, 0x84, 0x00, 0x33, 0xFF}                     // type 5

	before := [][]byte{sps, pps, idr}
	printNalusH264("Before injection", before)

	uuid := [16]byte{
		0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88,
		0x99, 0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0xFF, 0x00,
	}
	extra := []byte("mediamtx-sei-h264")

	after := injectSEIH264(before, uuid, extra)
	printNalusH264("After injection", after)

	// Marshal → Annex-B
	stream, err := h264.AnnexB(after).Marshal()
	if err != nil {
		log.Fatal("marshal:", err)
	}
	fmt.Printf("Annex-B stream size: %d bytes\n", len(stream))

	// Unmarshal and verify
	var decoded h264.AnnexB
	if err := decoded.Unmarshal(stream); err != nil {
		log.Fatal("unmarshal:", err)
	}
	fmt.Printf("\n--- Verification (re-parsed from Annex-B) ---\n")
	printNalusH264("Decoded", [][]byte(decoded))
}

func printNalusH264(label string, nalus [][]byte) {
	fmt.Printf("%s: %d NALUs\n", label, len(nalus))
	for i, nalu := range nalus {
		if len(nalu) == 0 {
			continue
		}
		t := h264.NALUType(nalu[0] & 0x1F)
		fmt.Printf("  [%d] %-30s  %d bytes\n", i, t, len(nalu))
		if t == h264.NALUTypeSEI {
			parseSEIBody(nalu[1:])
		}
	}
}

// ─── H.265 demo ──────────────────────────────────────────────────────────────

func demoH265() {
	fmt.Println("\n═══════════════════════════════")
	fmt.Println(" H.265 SEI Injection Demo")
	fmt.Println("═══════════════════════════════")

	// Minimal synthetic access unit
	// VPS  type=32  → byte0=(32<<1)=0x40, byte1=0x01
	vps := []byte{0x40, 0x01, 0x0C, 0x01, 0xFF, 0xFF}
	// SPS  type=33  → byte0=0x42, byte1=0x01
	sps := []byte{0x42, 0x01, 0x01, 0x01, 0x60, 0x00}
	// PPS  type=34  → byte0=0x44, byte1=0x01
	pps := []byte{0x44, 0x01, 0xC1, 0x72, 0xB4, 0x62}
	// IDR_W_RADL type=19 → byte0=(19<<1)=0x26, byte1=0x01
	idr := []byte{0x26, 0x01, 0xAF, 0x06, 0x40, 0x00}

	before := [][]byte{vps, sps, pps, idr}
	printNalusH265("Before injection", before)

	uuid := [16]byte{
		0xAB, 0xCD, 0xEF, 0x01, 0x23, 0x45, 0x67, 0x89,
		0xAB, 0xCD, 0xEF, 0x01, 0x23, 0x45, 0x67, 0x89,
	}
	extra := []byte("mediamtx-sei-h265")

	after := injectSEIH265(before, uuid, extra)
	printNalusH265("After injection", after)

	// Marshal → Annex-B (H.265 uses the same start-code format as H.264)
	stream, err := h264.AnnexB(after).Marshal()
	if err != nil {
		log.Fatal("marshal:", err)
	}
	fmt.Printf("Annex-B stream size: %d bytes\n", len(stream))

	// Unmarshal and verify
	var decoded h264.AnnexB
	if err := decoded.Unmarshal(stream); err != nil {
		log.Fatal("unmarshal:", err)
	}
	fmt.Printf("\n--- Verification (re-parsed from Annex-B) ---\n")
	printNalusH265("Decoded", [][]byte(decoded))
}

func printNalusH265(label string, nalus [][]byte) {
	fmt.Printf("%s: %d NALUs\n", label, len(nalus))
	for i, nalu := range nalus {
		if len(nalu) < 2 {
			continue
		}
		t := h265.NALUType((nalu[0] >> 1) & 0x3F)
		fmt.Printf("  [%d] %-30s  %d bytes\n", i, t, len(nalu))
		if t == h265.NALUType_PREFIX_SEI_NUT {
			parseSEIBody(nalu[2:]) // skip 2-byte H.265 NAL header
		}
	}
}

// ─── main ────────────────────────────────────────────────────────────────────

func main() {
	demoH264()
	demoH265()
}
