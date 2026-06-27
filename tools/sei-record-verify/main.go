// sei-record-verify reads a mediamtx fMP4 recording file and reports whether
// every video frame contains a user_data_unregistered SEI (payloadType=5).
//
// Usage:
//
//	go run ./tools/sei-record-verify/ <file.mp4>
//	go run ./tools/sei-record-verify/ <directory>   # scans and picks the latest .mp4
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	mch264 "github.com/bluenviron/mediacommon/v2/pkg/codecs/h264"
	mch265 "github.com/bluenviron/mediacommon/v2/pkg/codecs/h265"
	"github.com/bluenviron/mediacommon/v2/pkg/formats/fmp4"
	mcodecs "github.com/bluenviron/mediacommon/v2/pkg/formats/mp4/codecs"
	_ "github.com/bluenviron/mediamtx/internal/recordstore" // register mtxi box
)

// ─── SEI parsing (same logic as sei-verify) ──────────────────────────────────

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

// ─── fMP4 Init reading ────────────────────────────────────────────────────────

// readInit reads the ftyp+moov header from the start of an fMP4 file and
// returns the parsed Init along with how many bytes it occupies.
func readInit(f *os.File) (*fmp4.Init, int64, error) {
	hdr := make([]byte, 8)

	// ftyp
	if _, err := io.ReadFull(f, hdr); err != nil {
		return nil, 0, fmt.Errorf("read ftyp header: %w", err)
	}
	if !bytes.Equal(hdr[4:], []byte("ftyp")) {
		return nil, 0, fmt.Errorf("ftyp box not found (got %q)", hdr[4:8])
	}
	ftypSize := int64(uint32(hdr[0])<<24 | uint32(hdr[1])<<16 | uint32(hdr[2])<<8 | uint32(hdr[3]))

	if _, err := f.Seek(ftypSize, io.SeekStart); err != nil {
		return nil, 0, err
	}

	// moov
	if _, err := io.ReadFull(f, hdr); err != nil {
		return nil, 0, fmt.Errorf("read moov header: %w", err)
	}
	if !bytes.Equal(hdr[4:], []byte("moov")) {
		return nil, 0, fmt.Errorf("moov box not found (got %q)", hdr[4:8])
	}
	moovSize := int64(uint32(hdr[0])<<24 | uint32(hdr[1])<<16 | uint32(hdr[2])<<8 | uint32(hdr[3]))

	initSize := ftypSize + moovSize

	// re-read ftyp+moov together for fmp4.Init.Unmarshal
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, 0, err
	}
	buf := make([]byte, initSize)
	if _, err := io.ReadFull(f, buf); err != nil {
		return nil, 0, fmt.Errorf("read init section: %w", err)
	}

	var init fmp4.Init
	if err := init.Unmarshal(bytes.NewReader(buf)); err != nil {
		return nil, 0, fmt.Errorf("parse init: %w", err)
	}

	return &init, initSize, nil
}

// ─── Track info ───────────────────────────────────────────────────────────────

type codecKind int

const (
	kindUnknown codecKind = iota
	kindH264
	kindH265
)

type trackInfo struct {
	id   int
	kind codecKind
}

func buildTrackMap(init *fmp4.Init) map[int]*trackInfo {
	m := make(map[int]*trackInfo)
	for _, t := range init.Tracks {
		kind := kindUnknown
		switch t.Codec.(type) {
		case *mcodecs.H264:
			kind = kindH264
		case *mcodecs.H265:
			kind = kindH265
		}
		m[t.ID] = &trackInfo{id: t.ID, kind: kind}
	}
	return m
}

// ─── Sample analysis ──────────────────────────────────────────────────────────

type stats struct {
	codec    string
	frames   int
	seiCount int
	lastUUID string
}

func (s *stats) onSample(payload []byte) {
	// AVCC → [][]byte NAL units (same format for both H264 and H265 in fMP4)
	var avcc mch264.AVCC
	if err := avcc.Unmarshal(payload); err != nil {
		return
	}
	s.frames++

	for _, nalu := range [][]byte(avcc) {
		if len(nalu) == 0 {
			continue
		}

		var isSEI bool
		var body []byte

		switch s.codec {
		case "H264":
			if mch264.NALUType(nalu[0]&0x1F) == mch264.NALUTypeSEI {
				isSEI = true
				body = nalu[1:]
			}
		case "H265":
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

		for _, m := range parseSEIMsgs(body) {
			if m.payloadType == 5 && len(m.payload) >= 16 {
				s.seiCount++
				s.lastUUID = hex.EncodeToString(m.payload[:16])

				if s.frames <= 5 || s.frames%30 == 0 {
					extra := m.payload[16:]
					fmt.Printf("  [%s frame %4d] SEI  UUID=%s  data=%s\n",
						s.codec, s.frames, s.lastUUID, fmtExtra(extra))
				}
			}
		}
	}
}

// ─── Main ─────────────────────────────────────────────────────────────────────

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, "Usage: sei-record-verify <file.mp4 or directory>\n")
		os.Exit(1)
	}

	path, err := resolvePath(os.Args[1])
	if err != nil {
		fatalf("%v", err)
	}

	fmt.Printf("Verifying: %s\n\n", path)

	f, err := os.Open(path)
	if err != nil {
		fatalf("open: %v", err)
	}
	defer f.Close()

	init, initSize, err := readInit(f)
	if err != nil {
		fatalf("read init: %v", err)
	}

	trackMap := buildTrackMap(init)

	// count video tracks
	videoTracks := 0
	for _, t := range trackMap {
		if t.kind != kindUnknown {
			videoTracks++
		}
	}
	if videoTracks == 0 {
		fatalf("no H264 or H265 tracks found in file")
	}

	fmt.Printf("Init: %d track(s), %d video track(s)\n\n", len(trackMap), videoTracks)

	// read remaining bytes (the Parts: moof+mdat pairs)
	if _, err = f.Seek(initSize, io.SeekStart); err != nil {
		fatalf("seek to parts: %v", err)
	}
	partBytes, err := io.ReadAll(f)
	if err != nil {
		fatalf("read parts: %v", err)
	}

	var parts fmp4.Parts
	if err = parts.Unmarshal(partBytes); err != nil {
		fatalf("parse parts: %v", err)
	}

	// one stats struct per track
	statMap := make(map[int]*stats)
	for _, t := range trackMap {
		if t.kind == kindH264 {
			statMap[t.id] = &stats{codec: "H264"}
		} else if t.kind == kindH265 {
			statMap[t.id] = &stats{codec: "H265"}
		}
	}

	for _, part := range parts {
		for _, track := range part.Tracks {
			st, ok := statMap[track.ID]
			if !ok {
				continue
			}
			for _, sample := range track.Samples {
				st.onSample(sample.Payload)
			}
		}
	}

	// summary
	fmt.Println()
	ok := true
	for _, st := range statMap {
		if st.frames == 0 {
			fmt.Printf("[%s] 0 frames\n", st.codec)
			ok = false
			continue
		}
		pct := float64(st.seiCount) / float64(st.frames) * 100.0
		fmt.Printf("[%s] frames=%d  SEI=%d  coverage=%.1f%%  lastUUID=%s\n",
			st.codec, st.frames, st.seiCount, pct, st.lastUUID)
		if st.seiCount < st.frames {
			ok = false
		}
	}
	fmt.Println()
	if ok {
		fmt.Println("PASS — all frames have SEI")
	} else {
		fmt.Println("FAIL — some frames are missing SEI")
		os.Exit(1)
	}
}

// resolvePath returns a .mp4 file path.
// If given a directory, it returns the latest .mp4 inside it (recursively).
func resolvePath(p string) (string, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() {
		return p, nil
	}
	// find all .mp4 files in directory tree
	var files []string
	_ = filepath.Walk(p, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.HasSuffix(path, ".mp4") {
			files = append(files, path)
		}
		return nil
	})
	if len(files) == 0 {
		return "", fmt.Errorf("no .mp4 files found in %s", p)
	}
	sort.Strings(files)
	return files[len(files)-1], nil
}

// ─── Helpers ─────────────────────────────────────────────────────────────────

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
