package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
)

// Public video orders accept the short, silent AVC profile produced by the
// bundled Wan encoder. This is a file-format gate, not a general media player.
const trialFrames = 33
const trialMaxMP4 = 128 << 20

var errTrialMP4 = errors.New("请交付内置视频规格的 MP4（832 × 480、16 帧/秒、33 帧、单条 H.264 视频轨道）")
var trialEncoderTag = regexp.MustCompile(`^Lavf[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$`)
var be32 = binary.BigEndian.Uint32

// Small metadata containers are parsed in memory. mdat is only inspected
// through bounded reads of the headers of individual encoded samples.
type trialBoxes map[string][]byte

func mp4Children(b []byte, required []string, optional ...string) (trialBoxes, error) {
	out := make(trialBoxes, len(required)+len(optional))
	for len(b) > 0 {
		if len(b) < 8 {
			return nil, errTrialMP4
		}
		size, name := int(be32(b)), string(b[4:8])
		if size < 8 || size > len(b) {
			return nil, errTrialMP4
		}
		if _, duplicate := out[name]; duplicate {
			return nil, errTrialMP4
		}
		if !slices.Contains(required, name) && !slices.Contains(optional, name) {
			return nil, errTrialMP4
		}
		out[name] = b[8:size]
		b = b[size:]
	}
	for _, key := range required {
		if _, ok := out[key]; !ok {
			return nil, errTrialMP4
		}
	}
	return out, nil
}

// Entries encoded by FFmpeg use version 0 and a single, local data reference.
func mp4Table(b []byte, count uint32, width int) bool {
	return len(b) == 8+int(count)*width && be32(b) == 0 && be32(b[4:]) == count
}

func checkTrialMP4(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > trialMaxMP4 {
		return errTrialMP4
	}
	var moov []byte
	seenType, seenFree := false, false
	for at := int64(0); at < st.Size(); {
		var head [8]byte
		if _, err = f.ReadAt(head[:], at); err != nil {
			return errTrialMP4
		}
		size := int64(be32(head[:]))
		if size < 8 || size > st.Size()-at {
			return errTrialMP4
		}
		switch string(head[4:]) {
		case "ftyp":
			if at != 0 || size != 32 {
				return errTrialMP4
			}
			var brands [24]byte
			if _, err := f.ReadAt(brands[:], 8); err != nil || string(brands[:]) != "isom\x00\x00\x02\x00isomiso2avc1mp41" {
				return errTrialMP4
			}
			seenType = true
		case "moov":
			if !seenType || moov != nil || size > 64<<10 {
				return errTrialMP4
			}
			moov = make([]byte, size-8)
			if _, err = f.ReadAt(moov, at+8); err != nil {
				return errTrialMP4
			}
		case "free":
			if moov == nil || seenFree || size != 8 {
				return errTrialMP4
			}
			seenFree = true
		case "mdat":
			if moov == nil || at+size != st.Size() {
				return errTrialMP4
			}
			return checkTrialMovie(f, moov, at+8, st.Size())
		default:
			return errTrialMP4
		}
		at += size
	}
	return errTrialMP4
}

func checkTrialMovie(f *os.File, movie []byte, mediaStart, mediaEnd int64) error {
	m, err := mp4Children(movie, []string{"mvhd", "trak"}, "udta")
	if err != nil {
		return err
	}
	h := m["mvhd"]
	if len(h) != 100 || be32(h) != 0 || be32(h[12:]) != 1000 || be32(h[16:]) != 2063 {
		return errTrialMP4
	}
	if udta, ok := m["udta"]; ok && !trialEncoderMetadata(udta) {
		return errTrialMP4
	}
	tr, err := mp4Children(m["trak"], []string{"tkhd", "mdia"}, "edts")
	if err != nil {
		return err
	}
	tk := tr["tkhd"]
	if len(tk) != 84 || be32(tk[76:]) != 832<<16 || be32(tk[80:]) != 480<<16 || be32(tk[20:]) != 2063 {
		return errTrialMP4
	}
	if edts, ok := tr["edts"]; ok {
		ed, err := mp4Children(edts, []string{"elst"})
		el := ed["elst"]
		if err != nil || !mp4Table(el, 1, 12) || be32(el[8:]) != 2063 || be32(el[12:]) > 4096 || be32(el[16:]) != 1<<16 {
			return errTrialMP4
		}
	}
	md, err := mp4Children(tr["mdia"], []string{"mdhd", "hdlr", "minf"})
	if err != nil {
		return err
	}
	d, handler := md["mdhd"], md["hdlr"]
	if len(d) != 24 || be32(d) != 0 || be32(d[12:]) != 16384 || be32(d[16:]) != trialFrames*1024 ||
		len(handler) != 37 || string(handler[8:12]) != "vide" || string(handler[24:]) != "VideoHandler\x00" {
		return errTrialMP4
	}
	mi, err := mp4Children(md["minf"], []string{"vmhd", "dinf", "stbl"})
	if err != nil || len(mi["vmhd"]) != 12 {
		return errTrialMP4
	}
	di, err := mp4Children(mi["dinf"], []string{"dref"})
	if err != nil {
		return err
	}
	ref := di["dref"]
	if !mp4Table(ref, 1, 12) || string(ref[8:]) != "\x00\x00\x00\x0curl \x00\x00\x00\x01" {
		return errTrialMP4
	}
	tables, err := mp4Children(mi["stbl"], []string{"stsd", "stts", "stsc", "stsz", "stco"}, "stss", "ctts")
	if err != nil || !trialAVC(tables["stsd"]) {
		return errTrialMP4
	}
	return checkTrialSamples(f, tables, mediaStart, mediaEnd)
}

// Only the short, plain encoder-version metadata is accepted. In particular,
// there is no arbitrary attachment, URL or second track in this profile.
func trialEncoderMetadata(b []byte) bool {
	u, err := mp4Children(b, []string{"meta"})
	m := u["meta"]
	if err != nil || len(m) < 4 || be32(m) != 0 {
		return false
	}
	meta, err := mp4Children(m[4:], []string{"hdlr", "ilst"})
	h := meta["hdlr"]
	if err != nil || len(h) != 25 || string(h[8:12]) != "mdir" {
		return false
	}
	items, err := mp4Children(meta["ilst"], []string{"\xa9too"})
	if err != nil {
		return false
	}
	encoder, err := mp4Children(items["\xa9too"], []string{"data"})
	tag := encoder["data"]
	return err == nil && len(tag) >= 9 && be32(tag) == 1 && be32(tag[4:]) == 0 && trialEncoderTag.Match(tag[8:])
}

func trialAVC(b []byte) bool {
	if len(b) < 8 || be32(b) != 0 || be32(b[4:]) != 1 {
		return false
	}
	desc, err := mp4Children(b[8:], []string{"avc1"})
	v := desc["avc1"]
	if err != nil || len(v) < 78 || binary.BigEndian.Uint16(v[6:]) != 1 ||
		binary.BigEndian.Uint16(v[24:]) != 832 || binary.BigEndian.Uint16(v[26:]) != 480 {
		return false
	}
	params, err := mp4Children(v[78:], []string{"avcC"}, "btrt")
	if err != nil {
		return false
	}
	if rate, ok := params["btrt"]; ok && len(rate) != 12 {
		return false
	}
	// The built-in libx264 encoder uses a fixed high-profile SPS/PPS at this
	// resolution and rate. Pin both parameter sets (including coded dimensions)
	// rather than trusting the MP4 labels or implementing an H.264 decoder.
	const wanAVCC = "\x01\x64\x00\x1e\xff\xe1\x00\x18\x67\x64\x00\x1e\xac\xd9\x40\xd0\x3d\xa1\x00\x00\x03\x00\x01\x00\x00\x03\x00\x20\x0f\x16\x2d\x96\x01\x00\x06\x68\xeb\xe0\x8c\xb2\x2c\xfd\xf8\xf8\x00"
	return string(params["avcC"]) == wanAVCC
}

func checkTrialSamples(f io.ReaderAt, t trialBoxes, start, end int64) error {
	times, chunks, offsets, sizes := t["stts"], t["stsc"], t["stco"], t["stsz"]
	if !mp4Table(times, 1, 8) || be32(times[8:]) != trialFrames || be32(times[12:]) != 1024 ||
		!mp4Table(chunks, 1, 12) || be32(chunks[8:]) != 1 || be32(chunks[12:]) != trialFrames || be32(chunks[16:]) != 1 ||
		!mp4Table(offsets, 1, 4) || int64(be32(offsets[8:])) != start ||
		len(sizes) != 12+4*trialFrames || be32(sizes) != 0 || be32(sizes[4:]) != 0 || be32(sizes[8:]) != trialFrames {
		return errTrialMP4
	}
	if ct, ok := t["ctts"]; ok {
		if len(ct) < 8 || !mp4Table(ct, be32(ct[4:]), 8) {
			return errTrialMP4
		}
		total := int64(0)
		for i := 8; i < len(ct); i += 8 {
			if be32(ct[i:]) == 0 || be32(ct[i+4:]) > trialFrames*1024 || be32(ct[i+4:])%1024 != 0 {
				return errTrialMP4
			}
			total += int64(be32(ct[i:]))
		}
		if total != trialFrames {
			return errTrialMP4
		}
	}
	if ss, ok := t["stss"]; ok {
		if len(ss) < 12 || !mp4Table(ss, be32(ss[4:]), 4) || be32(ss[8:]) != 1 {
			return errTrialMP4
		}
		var prev uint32
		for i := 8; i < len(ss); i += 4 {
			n := be32(ss[i:])
			if n <= prev || n > trialFrames {
				return errTrialMP4
			}
			prev = n
		}
	}
	at := start
	for i := 0; i < trialFrames; i++ {
		n := int64(be32(sizes[12+i*4:]))
		if n < 6 || n > end-at || !trialPicture(f, at, at+n, i == 0) {
			return errTrialMP4
		}
		at += n
	}
	if at != end {
		return errTrialMP4
	}
	return nil
}

// Both supported encoders emit a single slice per picture. The isolated
// PyAV runner requests one codec thread so this stays true across host CPUs.
// No in-band parameter sets or payloads beyond the bounded x264 user-data SEI.
func trialPicture(f io.ReaderAt, at, end int64, first bool) bool {
	for pass := 0; pass < 2 && at+5 <= end; pass++ {
		var h [5]byte
		if _, err := f.ReadAt(h[:], at); err != nil || h[4]&0x80 != 0 {
			return false
		}
		n := int64(be32(h[:]))
		if n < 2 || n > end-at-4 {
			return false
		}
		at += 4 + n
		switch h[4] & 31 {
		case 1, 5:
			return at == end && (!first || h[4]&31 == 5)
		case 6:
			if !first || pass != 0 || n > 4096 || !trialEncoderSEI(f, at-n, n) {
				return false
			}
		default:
			return false
		}
	}
	return false
}

func trialEncoderSEI(f io.ReaderAt, off, size int64) bool {
	data := make([]byte, size)
	if _, err := f.ReadAt(data, off); err != nil || len(data) < 24 || data[1] != 5 {
		return false
	}
	i, n := 2, 0
	for i < len(data) && data[i] == 255 {
		n += 255
		i++
	}
	if i >= len(data) {
		return false
	}
	n += int(data[i])
	i++
	if n < 20 || i+n+1 != len(data) || data[len(data)-1] != 0x80 {
		return false
	}
	const x264UUID = "\xdc\x45\xe9\xbd\xe6\xd9\x48\xb7\x96\x2c\xd8\x20\xd9\x23\xee\xef"
	payload := data[i : i+n]
	if string(payload[:16]) != x264UUID || !bytes.HasPrefix(payload[16:], []byte("x264 - ")) || payload[n-1] != 0 {
		return false
	}
	for _, c := range payload[16 : n-1] {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}
