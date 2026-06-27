// sei-verify connects to an RTSP stream, reads each H.264/H.265 access unit,
// and reports whether a user_data_unregistered SEI (payloadType=5) is present.
//
// Usage: go run ./tools/sei-verify/ [rtsp-url]
// Default URL: rtsp://100.64.0.153:8554/test
package main

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"time"

	"github.com/bluenviron/gortsplib/v5"
	"github.com/bluenviron/gortsplib/v5/pkg/base"
	"github.com/bluenviron/gortsplib/v5/pkg/format"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph264"
	"github.com/bluenviron/gortsplib/v5/pkg/format/rtph265"
	mch264 "github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	mch265 "github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
	"github.com/pion/rtp"
)

// ─── SEI parsing ─────────────────────────────────────────────────────────────

type seiMsg struct {
	payloadType int
	payload     []byte
}

func parseSEIMsgs(body []byte) []seiMsg {
	var msgs []seiMsg
	pos := 0
	for pos < len(body) {
		if body[pos] == 0x80 {
			break
		}
		pt := 0
		for pos < len(body) && body[pos] == 0xFF {
			pt += 255
			pos++
		}
		if pos >= len(body) {
			break
		}
		pt += int(body[pos])
		pos++

		sz := 0
		for pos < len(body) && body[pos] == 0xFF {
			sz += 255
			pos++
		}
		if pos >= len(body) {
			break
		}
		sz += int(body[pos])
		pos++

		if pos+sz > len(body) {
			break
		}
		msgs = append(msgs, seiMsg{pt, body[pos : pos+sz]})
		pos += sz
	}
	return msgs
}

// ─── Counters ────────────────────────────────────────────────────────────────

type stats struct {
	codec    string
	frames   int
	seiFound int
	lastUUID string
}

func (s *stats) onAU(au [][]byte) {
	s.frames++
	for _, nalu := range au {
		if len(nalu) == 0 {
			continue
		}

		var isSEI bool
		var body []byte

		if s.codec == "H264" {
			if mch264.NALUType(nalu[0]&0x1F) == mch264.NALUTypeSEI {
				isSEI = true
				body = nalu[1:]
			}
		} else { // H265
			if len(nalu) < 2 {
				continue
			}
			if mch265.NALUType((nalu[0]>>1)&0x3F) == mch265.NALUType_PREFIX_SEI_NUT {
				isSEI = true
				body = nalu[2:]
			}
		}

		if !isSEI {
			continue
		}

		msgs := parseSEIMsgs(body)
		for _, m := range msgs {
			if m.payloadType == 5 && len(m.payload) >= 16 {
				s.seiFound++
				s.lastUUID = hex.EncodeToString(m.payload[:16])

				// print the first 5 frames then every 30th
				if s.frames <= 5 || s.frames%30 == 0 {
					extra := m.payload[16:]
					dataStr := fmtExtra(extra)
					fmt.Printf("  [frame %4d] SEI  UUID=%s  data=%s\n",
						s.frames, s.lastUUID, dataStr)
				}
			}
		}
	}
}

// ─── main ────────────────────────────────────────────────────────────────────

func main() {
	url := "rtsp://100.64.0.153:8554/test"
	if len(os.Args) > 1 {
		url = os.Args[1]
	}

	fmt.Printf("Connecting to %s ...\n\n", url)

	u, err := base.ParseURL(url)
	if err != nil {
		fatalf("parse URL: %v", err)
	}

	c := gortsplib.Client{
		Scheme: u.Scheme,
		Host:   u.Host,
	}
	err = c.Start()
	if err != nil {
		fatalf("start: %v", err)
	}
	defer c.Close()

	desc, _, err := c.Describe(u)
	if err != nil {
		fatalf("describe: %v", err)
	}
	fmt.Printf("Stream: %d media(s)\n\n", len(desc.Medias))

	tracked := false

	// ── H.264 ──
	var h264Format *format.H264
	if h264Media := desc.FindFormat(&h264Format); h264Media != nil {
		tracked = true
		fmt.Println("[H264] track found — setting up")

		rtpDec, err := h264Format.CreateDecoder()
		if err != nil {
			fatalf("H264 decoder: %v", err)
		}

		_, err = c.Setup(desc.BaseURL, h264Media, 0, 0)
		if err != nil {
			fatalf("H264 setup: %v", err)
		}

		st := &stats{codec: "H264"}

		c.OnPacketRTP(h264Media, h264Format, func(pkt *rtp.Packet) {
			au, err := rtpDec.Decode(pkt)
			if err != nil {
				if err != rtph264.ErrNonStartingPacketAndNoPrevious &&
					err != rtph264.ErrMorePacketsNeeded {
					fmt.Printf("H264 decode err: %v\n", err)
				}
				return
			}
			st.onAU(au)
		})

		defer func() { printSummary("H264", st) }()
	}

	// ── H.265 ──
	var h265Format *format.H265
	if h265Media := desc.FindFormat(&h265Format); h265Media != nil {
		tracked = true
		fmt.Println("[H265] track found — setting up")

		rtpDec, err := h265Format.CreateDecoder()
		if err != nil {
			fatalf("H265 decoder: %v", err)
		}

		_, err = c.Setup(desc.BaseURL, h265Media, 0, 0)
		if err != nil {
			fatalf("H265 setup: %v", err)
		}

		st := &stats{codec: "H265"}

		c.OnPacketRTP(h265Media, h265Format, func(pkt *rtp.Packet) {
			au, err := rtpDec.Decode(pkt)
			if err != nil {
				if err != rtph265.ErrNonStartingPacketAndNoPrevious &&
					err != rtph265.ErrMorePacketsNeeded {
					fmt.Printf("H265 decode err: %v\n", err)
				}
				return
			}
			st.onAU(au)
		})

		defer func() { printSummary("H265", st) }()
	}

	if !tracked {
		fmt.Println("No H264 or H265 track found in stream.")
		return
	}

	_, err = c.Play(nil)
	if err != nil {
		fatalf("play: %v", err)
	}

	fmt.Printf("\nReading for 30 s (Ctrl-C to stop early)...\n\n")
	time.Sleep(30 * time.Second)
	fmt.Println()
}

func printSummary(codec string, st *stats) {
	if st.frames == 0 {
		fmt.Printf("[%s] 0 frames received\n", codec)
		return
	}
	pct := float64(st.seiFound) / float64(st.frames) * 100
	fmt.Printf("[%s] frames=%d  SEI=%d  coverage=%.1f%%  lastUUID=%s\n",
		codec, st.frames, st.seiFound, pct, st.lastUUID)
}

// fmtExtra formats extra bytes: JSON string if printable, pts if 8 bytes, else hex.
func fmtExtra(b []byte) string {
	if len(b) == 0 {
		return "(empty)"
	}
	if isPrintable(b) {
		return string(b)
	}
	if len(b) == 8 {
		return fmt.Sprintf("pts=%d", int64(binary.BigEndian.Uint64(b)))
	}
	if len(b) == 16 {
		return "uuid=" + hex.EncodeToString(b)
	}
	return hex.EncodeToString(b)
}

func isPrintable(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c > 0x7E {
			return false
		}
	}
	return true
}

func fatalf(f string, a ...any) {
	fmt.Fprintf(os.Stderr, "ERROR: "+f+"\n", a...)
	os.Exit(1)
}
