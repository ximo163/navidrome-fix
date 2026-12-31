// Package audiohash identifies a song by the bytes of its audio, leaving out tags and covers, so the
// result survives any change to them. It compares bytes, not sound: another encoding of the same
// recording is another song.
package audiohash

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"

	"github.com/navidrome/navidrome/model"
)

// Sum is the MD5 of a song. Sums of different kinds never match.
type Sum struct {
	Kind model.AudioHashKind
	MD5  string
}

// errLayout means the file is not laid out as its format requires, or the format is not known.
var errLayout = errors.New("cannot tell the audio from the tags")

// SumFile reads the audio of the file, or all of it when the audio cannot be singled out.
func SumFile(path string) (Sum, error) {
	f, err := os.Open(path)
	if err != nil {
		return Sum{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Sum{}, err
	}
	return sum(f, info.Size())
}

func sum(r io.ReaderAt, size int64) (Sum, error) {
	h := md5.New()
	err := hashAudio(h, r, size)
	if err == nil {
		return Sum{Kind: model.AudioHashAudio, MD5: hex.EncodeToString(h.Sum(nil))}, nil
	}
	if !errors.Is(err, errLayout) {
		return Sum{}, err
	}
	h.Reset()
	if err := copyRange(h, r, 0, size); err != nil {
		return Sum{}, err
	}
	return Sum{Kind: model.AudioHashFile, MD5: hex.EncodeToString(h.Sum(nil))}, nil
}

var asfHeader = []byte{0x30, 0x26, 0xB2, 0x75, 0x8E, 0x66, 0xCF, 0x11, 0xA6, 0xD9, 0x00, 0xAA, 0x00, 0x62, 0xCE, 0x6C}
var asfData = []byte{0x36, 0x26, 0xB2, 0x75, 0x8E, 0x66, 0xCF, 0x11, 0xA6, 0xD9, 0x00, 0xAA, 0x00, 0x62, 0xCE, 0x6C}

func hashAudio(h hash.Hash, r io.ReaderAt, size int64) error {
	start, err := skipID3v2(r, size)
	if err != nil {
		return err
	}
	head, err := read(r, size, start, 16)
	if err != nil {
		return err
	}
	switch {
	case bytes.HasPrefix(head, []byte("fLaC")):
		return hashFLAC(h, r, start, size)
	case bytes.HasPrefix(head, []byte("OggS")):
		return hashOgg(h, r, start, size)
	case bytes.Equal(head[4:8], []byte("ftyp")):
		return hashMP4(h, r, size)
	case bytes.HasPrefix(head, []byte("RIFF")) && bytes.Equal(head[8:12], []byte("WAVE")):
		return hashChunks(h, r, size, "data", binary.LittleEndian)
	case bytes.HasPrefix(head, []byte("FORM")) && bytes.HasPrefix(head[8:12], []byte("AIF")):
		return hashChunks(h, r, size, "SSND", binary.BigEndian)
	case bytes.HasPrefix(head, []byte("DSD ")):
		return hashDSF(h, r, size)
	case bytes.Equal(head, asfHeader):
		return hashASF(h, r, size)
	case isTaggedAtEnd(head):
		end, err := skipTrailingTags(r, start, size)
		if err != nil {
			return err
		}
		return hashRange(h, r, start, end-start, size)
	}
	return errLayout
}

// isTaggedAtEnd recognizes the formats that are a plain stream, with tags only before and after it:
// MP3 and AAC, Monkey's Audio, WavPack, Musepack and True Audio.
func isTaggedAtEnd(head []byte) bool {
	if head[0] == 0xFF && head[1]&0xE0 == 0xE0 {
		return true
	}
	for _, magic := range []string{"MAC ", "wvpk", "MPCK", "MP+", "TTA1", "TTA2"} {
		if bytes.HasPrefix(head, []byte(magic)) {
			return true
		}
	}
	return false
}

// skipID3v2 returns where the content starts. Some programs write a second tag instead of replacing the first.
func skipID3v2(r io.ReaderAt, size int64) (int64, error) {
	var pos int64
	for {
		head, err := read(r, size, pos, 10)
		if err != nil {
			return 0, err
		}
		if !bytes.HasPrefix(head, []byte("ID3")) {
			return pos, nil
		}
		length := int64(10)
		for i, b := range head[6:10] {
			if b >= 0x80 {
				return 0, errLayout
			}
			length += int64(b) << (7 * (3 - i))
		}
		if head[5]&0x10 != 0 {
			length += 10 // footer
		}
		pos += length
	}
}

// skipTrailingTags returns where the content ends: before any ID3v1, Lyrics3v2 and APE tags.
func skipTrailingTags(r io.ReaderAt, start, size int64) (int64, error) {
	end := size
	for {
		length, err := trailingTagSize(r, start, end)
		if err != nil {
			return 0, err
		}
		if length == 0 {
			return end, nil
		}
		end -= length
		if end <= start {
			return 0, errLayout
		}
	}
}

// trailingTagSize returns the size of the tag that ends at end, or zero if there is none.
func trailingTagSize(r io.ReaderAt, start, end int64) (int64, error) {
	if end-start >= 128 {
		tag, err := read(r, end, end-128, 3)
		if err != nil {
			return 0, err
		}
		if bytes.Equal(tag, []byte("TAG")) {
			return 128, nil
		}
	}
	if end-start < 32 {
		return 0, nil
	}
	foot, err := read(r, end, end-32, 32)
	if err != nil {
		return 0, err
	}
	switch {
	case bytes.HasPrefix(foot, []byte("APETAGEX")):
		length := int64(binary.LittleEndian.Uint32(foot[12:])) // includes the footer
		if length < 32 {
			return 0, errLayout
		}
		if binary.LittleEndian.Uint32(foot[20:])&(1<<31) != 0 {
			length += 32 // header
		}
		return length, nil
	case bytes.HasSuffix(foot, []byte("LYRICS200")):
		var length int64
		if _, err := fmt.Sscanf(string(foot[17:23]), "%06d", &length); err != nil {
			return 0, errLayout
		}
		return length + 15, nil // its size field and end marker
	}
	return 0, nil
}

func hashFLAC(h hash.Hash, r io.ReaderAt, start, size int64) error {
	pos := start + 4
	for last := false; !last; {
		block, err := read(r, size, pos, 4)
		if err != nil {
			return err
		}
		last = block[0]&0x80 != 0
		pos += 4 + int64(block[1])<<16 + int64(block[2])<<8 + int64(block[3])
	}
	end, err := skipTrailingTags(r, pos, size)
	if err != nil {
		return err
	}
	return hashRange(h, r, pos, end-pos, size)
}

// hashMP4 reads the media data boxes. Tags and covers are in the "moov" box.
func hashMP4(h hash.Hash, r io.ReaderAt, size int64) error {
	found := false
	for pos := int64(0); pos+8 <= size; {
		box, err := read(r, size, pos, 8)
		if err != nil {
			return err
		}
		length, header := int64(binary.BigEndian.Uint32(box)), int64(8)
		switch length {
		case 0: // up to the end of the file
			length = size - pos
		case 1:
			long, err := read(r, size, pos+8, 8)
			if err != nil {
				return err
			}
			length, header = int64(binary.BigEndian.Uint64(long)), 16
		}
		if length < header || length > size-pos {
			return errLayout
		}
		if string(box[4:8]) == "mdat" {
			if err := hashRange(h, r, pos+header, length-header, size); err != nil {
				return err
			}
			found = true
		}
		pos += length
	}
	if !found {
		return errLayout
	}
	return nil
}

// hashChunks reads the audio chunk of a WAV or AIFF file.
func hashChunks(h hash.Hash, r io.ReaderAt, size int64, name string, order binary.ByteOrder) error {
	for pos := int64(12); pos+8 <= size; {
		chunk, err := read(r, size, pos, 8)
		if err != nil {
			return err
		}
		length := int64(order.Uint32(chunk[4:]))
		if string(chunk[:4]) == name {
			return hashRange(h, r, pos+8, length, size)
		}
		pos += 8 + length + length%2
	}
	return errLayout
}

func hashDSF(h hash.Hash, r io.ReaderAt, size int64) error {
	for pos := int64(0); pos+12 <= size; {
		chunk, err := read(r, size, pos, 12)
		if err != nil {
			return err
		}
		length := int64(binary.LittleEndian.Uint64(chunk[4:]))
		if length < 12 || length > size-pos {
			return errLayout
		}
		if string(chunk[:4]) == "data" {
			return hashRange(h, r, pos+12, length-12, size)
		}
		pos += length
	}
	return errLayout
}

func hashASF(h hash.Hash, r io.ReaderAt, size int64) error {
	for pos := int64(0); pos+24 <= size; {
		object, err := read(r, size, pos, 24)
		if err != nil {
			return err
		}
		length := int64(binary.LittleEndian.Uint64(object[16:]))
		if length < 24 || length > size-pos {
			return errLayout
		}
		if bytes.Equal(object[:16], asfData) {
			return hashRange(h, r, pos+24, length-24, size)
		}
		pos += length
	}
	return errLayout
}

// hashOgg reads the packets after the header ones. It skips the page headers, because a tag that needs
// more pages renumbers all the pages after it.
func hashOgg(h hash.Hash, r io.ReaderAt, start, size int64) error {
	packets := oggPackets{hash: h}
	in := io.NewSectionReader(r, start, size-start)
	var serial []byte
	for {
		page, segments, err := readOggPage(in)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if serial == nil {
			serial = page[14:18]
		} else if !bytes.Equal(serial, page[14:18]) {
			return errLayout // several streams
		}
		for _, segment := range segments {
			if err := packets.add(segment); err != nil {
				return err
			}
		}
	}
	if packets.count == 0 || packets.count <= packets.headers {
		return errLayout
	}
	return nil
}

// readOggPage returns the header and the segments of the next page, and io.EOF if there is none.
func readOggPage(in io.Reader) ([]byte, [][]byte, error) {
	page := make([]byte, 27)
	if _, err := io.ReadFull(in, page); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil, io.EOF
		}
		return nil, nil, layoutError(err)
	}
	if !bytes.HasPrefix(page, []byte("OggS")) {
		return nil, nil, errLayout
	}
	lengths := make([]byte, page[26])
	if _, err := io.ReadFull(in, lengths); err != nil {
		return nil, nil, layoutError(err)
	}
	segments := make([][]byte, len(lengths))
	for i, length := range lengths {
		segments[i] = make([]byte, length)
		if _, err := io.ReadFull(in, segments[i]); err != nil {
			return nil, nil, layoutError(err)
		}
	}
	return page, segments, nil
}

// oggPackets puts segments together into packets, and hashes those with audio.
type oggPackets struct {
	hash    hash.Hash
	first   []byte // the first packet, which names the codec
	headers int    // how many packets come before the audio
	count   int    // complete packets
}

func (p *oggPackets) add(segment []byte) error {
	if p.count == 0 {
		p.first = append(p.first, segment...)
	} else if p.count >= p.headers {
		p.hash.Write(segment)
	}
	if len(segment) == 255 {
		return nil // The packet goes on
	}
	p.count++
	if p.count == 1 {
		if p.headers = oggHeaders(p.first); p.headers == 0 {
			return errLayout
		}
	}
	return nil
}

// oggHeaders returns how many packets come before the audio, or zero if the codec is not known.
func oggHeaders(first []byte) int {
	switch {
	case bytes.HasPrefix(first, []byte("\x01vorbis")):
		return 3
	case bytes.HasPrefix(first, []byte("OpusHead")), bytes.HasPrefix(first, []byte("Speex   ")):
		return 2
	case bytes.HasPrefix(first, []byte("\x7fFLAC")) && len(first) >= 9:
		// Zero means the file does not say
		if n := int(binary.BigEndian.Uint16(first[7:])); n > 0 {
			return n + 1
		}
	}
	return 0
}

// read returns exactly n bytes, and errLayout if the file ends before.
func read(r io.ReaderAt, size, pos int64, n int) ([]byte, error) {
	if pos < 0 || pos+int64(n) > size {
		return nil, errLayout
	}
	buf := make([]byte, n)
	if _, err := r.ReadAt(buf, pos); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return buf, nil
}

func hashRange(h hash.Hash, r io.ReaderAt, pos, length, size int64) error {
	if length <= 0 || pos+length > size {
		return errLayout
	}
	return copyRange(h, r, pos, length)
}

func copyRange(h hash.Hash, r io.ReaderAt, pos, length int64) error {
	_, err := io.CopyN(h, io.NewSectionReader(r, pos, length), length)
	return err
}

func layoutError(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errLayout
	}
	return err
}
