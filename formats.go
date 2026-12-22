package main

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var formats = map[string]string{".jpeg": "JPEG", ".jpg": "JPEG", ".gif": "GIF", ".png": "PNG", ".mp4": "MP4", ".mov": "MOV", ".m4v": "M4V", ".webp": "WebP", ".avi": "AVI", ".mkv": "MKV", ".webm": "WebM"}

func format(path string) string { return formats[strings.ToLower(filepath.Ext(path))] }

// Only add formats here after playback and round-trip checks on disposable samples.
func verified(kind string) bool {
	switch kind {
	case "JPEG", "PNG", "GIF", "WebP", "MP4", "M4V", "MOV", "AVI", "MKV", "WebM":
		return true
	default:
		return false
	}
}

var invalid = errors.New("文件结构不明确")
var be = binary.BigEndian
var le = binary.LittleEndian

// A patch replaces a short trailer or appends a chunk. RIFF also needs a size fixup.
type patch struct {
	offset           int64
	old, data        []byte
	riff             bool
	sizeAt           int64
	oldSize, newSize []byte
}

func inspect(f *os.File, n int64, kind string) (patch, error) {
	var p patch
	read := func(off int64, length int) []byte {
		b := make([]byte, length)
		if _, err := f.ReadAt(b, off); err != nil {
			return nil
		}
		return b
	}
	if n < 12 {
		return p, invalid
	}
	h := read(0, 12)
	if h == nil {
		return p, invalid
	}
	token := make([]byte, 16)
	rand.Read(token)
	payload := []byte(hex.EncodeToString(token))
	p.offset = n
	switch kind {
	case "JPEG":
		if string(h[:3]) != "\xff\xd8\xff" || string(read(n-2, 2)) != "\xff\xd9" {
			return p, invalid
		}
		p.offset -= 2
		p.data = append([]byte{255, 254, 0, 34}, payload...)
	case "GIF":
		if (string(h[:6]) != "GIF87a" && string(h[:6]) != "GIF89a") || n < 15 || string(read(n-1, 1)) != ";" {
			return p, invalid
		}
		p.offset--
		p.data = append(append([]byte{33, 254, 32}, payload...), 0)
	case "PNG":
		if string(h[:8]) != "\x89PNG\r\n\x1a\n" || string(read(12, 4)) != "IHDR" || string(read(n-12, 12)) != "\x00\x00\x00\x00IEND\xaeB\x60\x82" {
			return p, invalid
		}
		p.offset -= 12
		block := append([]byte("tEXtHashQuick\x00"), payload...)
		p.data = append(be.AppendUint32(nil, uint32(len(block)-4)), block...)
		p.data = be.AppendUint32(p.data, crc32.ChecksumIEEE(block))
	case "MP4", "M4V", "MOV":
		if string(h[4:8]) != "ftyp" {
			return p, invalid
		}
		var movie, media bool
		for pos := int64(0); pos < n; {
			b := read(pos, 8)
			if b == nil {
				return p, invalid
			}
			size := int64(be.Uint32(b))
			minSize := int64(8)
			if size == 1 {
				ext := read(pos+8, 8)
				if ext == nil {
					return p, invalid
				}
				size = int64(be.Uint64(ext))
				minSize = 16
			}
			if size < minSize || size > n-pos {
				return p, invalid
			}
			switch string(b[4:]) {
			case "moov":
				movie = true
			case "mdat":
				media = true
			}
			pos += size
		}
		if !movie || !media {
			return p, invalid
		}
		p.data = append([]byte("\x00\x00\x00\x28free"), payload...)
	case "WebP", "AVI":
		if string(h[:4]) != "RIFF" || string(h[8:]) != map[string]string{"WebP": "WEBP", "AVI": "AVI "}[kind] || int64(le.Uint32(h[4:])) != n-8 || n+32 > 0xffffffff || n%2 != 0 {
			return p, invalid
		}
		for pos := int64(12); pos < n; {
			b := read(pos, 8)
			if b == nil {
				return p, invalid
			}
			size := int64(le.Uint32(b[4:]))
			pos += 8 + size + size%2
			if pos > n {
				return p, invalid
			}
		}
		if n == 12 {
			return p, invalid
		}
		p.riff = true
		p.data = append([]byte("JUNK\x20\x00\x00\x00"), payload...)
	case "MKV", "WebM":
		if string(h[:4]) != "\x1a\x45\xdf\xa3" {
			return p, invalid
		}
		width, size, ok := vint(h[4:])
		if !ok || size > 4096 {
			return p, invalid
		}
		header := read(4+int64(width), int(size))
		if header == nil {
			return p, invalid
		}
		doc := map[string]string{"MKV": "matroska", "WebM": "webm"}[kind]
		if !strings.Contains(string(header), "\x42\x82"+string([]byte{128 + byte(len(doc))})+doc) {
			return p, invalid
		}
		pos := 4 + int64(width) + size
		seg := read(pos, 12)
		if seg == nil || string(seg[:4]) != "\x18\x53\x80\x67" {
			return p, invalid
		}
		w, s, ok := vint(seg[4:])
		if !ok || (s != (1<<(7*w))-1 && pos+4+int64(w)+s != n) {
			return p, invalid
		}
		p.data = append([]byte{0xec, 0xa0}, payload...)
		// Preserve the VINT width so existing cue offsets stay valid.
		limit := int64(1) << (7 * w)
		if s != limit-1 {
			next := s + int64(len(p.data))
			if next >= limit-1 {
				return p, invalid
			}
			p.sizeAt = pos + 4
			p.oldSize = seg[4 : 4+w]
			p.newSize = be.AppendUint64(nil, uint64(limit|next))[8-w:]
		}
	default:
		return p, invalid
	}
	p.old = read(p.offset, int(n-p.offset))
	if p.old == nil {
		return p, io.ErrUnexpectedEOF
	}
	p.data = append(p.data, p.old...)
	return p, nil
}

func vint(b []byte) (int, int64, bool) {
	for i := 1; i <= 8 && i <= len(b); i++ {
		mask := byte(1 << (8 - i))
		if b[0]&mask == 0 {
			continue
		}
		v := int64(b[0] & (mask - 1))
		for _, x := range b[1:i] {
			v = v<<8 | int64(x)
		}
		return i, v, true
	}
	return 0, 0, false
}

func (p patch) apply(f *os.File, undo bool) error {
	data := p.data
	if undo {
		data = p.old
	}
	_, err := f.WriteAt(data, p.offset)
	end := p.offset + int64(len(data))
	if undo {
		err = errors.Join(err, f.Truncate(end))
	}
	if p.riff && (err == nil || undo) {
		_, e := f.WriteAt(le.AppendUint32(nil, uint32(end-8)), 4)
		err = errors.Join(err, e)
	}
	if p.sizeAt != 0 && (err == nil || undo) {
		size := p.newSize
		if undo {
			size = p.oldSize
		}
		_, e := f.WriteAt(size, p.sizeAt)
		err = errors.Join(err, e)
	}
	return errors.Join(err, f.Sync())
}
