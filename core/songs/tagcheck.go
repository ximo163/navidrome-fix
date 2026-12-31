package songs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/navidrome/navidrome/core/audiohash"
	"github.com/navidrome/navidrome/model"
	"go.senan.xyz/taglib"
)

// rawNames are the names that each tag has in ID3v2, MP4 and ASF files.
var rawNames = map[string][]string{
	taglib.Title:                     {"TIT2", "\u00a9nam", "Title"},
	taglib.TitleSort:                 {"TSOT", "sonm", "WM/TitleSortOrder"},
	taglib.Artist:                    {"TPE1", "\u00a9ART", "Author"},
	taglib.Artists:                   {"TXXX:ARTISTS", "----:com.apple.iTunes:ARTISTS", "WM/ARTISTS"},
	taglib.ArtistSort:                {"TSOP", "soar", "WM/ArtistSortOrder"},
	taglib.MusicBrainzArtistID:       {"TXXX:MusicBrainz Artist Id", "----:com.apple.iTunes:MusicBrainz Artist Id", "MusicBrainz/Artist Id"},
	taglib.Album:                     {"TALB", "\u00a9alb", "WM/AlbumTitle"},
	taglib.AlbumSort:                 {"TSOA", "soal", "WM/AlbumSortOrder"},
	taglib.MusicBrainzAlbumID:        {"TXXX:MusicBrainz Album Id", "----:com.apple.iTunes:MusicBrainz Album Id", "MusicBrainz/Album Id"},
	taglib.MusicBrainzReleaseGroupID: {"TXXX:MusicBrainz Release Group Id", "----:com.apple.iTunes:MusicBrainz Release Group Id", "MusicBrainz/Release Group Id"},
	taglib.AlbumArtist:               {"TPE2", "aART", "WM/AlbumArtist"},
	"ALBUMARTISTS":                   {"TXXX:ALBUMARTISTS", "----:com.apple.iTunes:ALBUMARTISTS", "WM/ALBUMARTISTS"},
	taglib.AlbumArtistSort:           {"TSO2", "TXXX:ALBUMARTISTSORT", "soaa", "WM/AlbumArtistSortOrder"},
	taglib.MusicBrainzAlbumArtistID:  {"TXXX:MusicBrainz Album Artist Id", "----:com.apple.iTunes:MusicBrainz Album Artist Id", "MusicBrainz/Album Artist Id"},
	taglib.Genre:                     {"TCON", "\u00a9gen", "gnre", "WM/Genre"},
	taglib.Date:                      {"TDRC", "\u00a9day", "WM/Year"},
	taglib.TrackNumber:               {"TRCK", "trkn:num", "WM/TrackNumber"},
	taglib.DiscNumber:                {"TPOS", "disk:num", "WM/PartOfSet"},
}

// contents is what must be the same before and after changing some tags of a file.
type contents struct {
	audio  audiohash.Sum
	tags   map[string][]string
	raw    map[string][]string
	images [][]byte
	frames map[string][]string
}

func readContents(path string) (*contents, error) {
	audio, err := audiohash.SumFile(path)
	if err != nil {
		return nil, err
	}
	if audio.Kind != model.AudioHashAudio {
		return nil, fmt.Errorf("%w: cannot tell the audio from the tags", ErrUnsafeEdit)
	}
	c := &contents{audio: audio}
	if c.frames, err = readID3Frames(path); err != nil {
		return nil, err
	}
	f, err := taglib.OpenReadOnly(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	c.tags, c.raw = f.Tags(), f.RawTags()
	for i := range f.Properties().Images {
		image, err := f.Image(i)
		if err != nil {
			return nil, err
		}
		c.images = append(c.images, image)
	}
	return c, nil
}

// checkEdit returns ErrUnsafeEdit unless the changed file has the new tags and everything else the
// original had.
func checkEdit(before, after *contents, changed map[string][]string) error {
	if before.audio != after.audio {
		return fmt.Errorf("%w: the audio changed", ErrUnsafeEdit)
	}
	if !slices.EqualFunc(before.images, after.images, bytes.Equal) {
		return fmt.Errorf("%w: the pictures changed", ErrUnsafeEdit)
	}
	rawChanged := map[string]bool{}
	tagChanged := map[string]bool{}
	for name, values := range changed {
		tagChanged[strings.ToUpper(name)] = true
		rawChanged[strings.ToUpper(name)] = true // FLAC, Ogg and others have no other names
		for _, raw := range rawNames[name] {
			rawChanged[strings.ToUpper(raw)] = true
		}
		if len(values) > 0 && !slices.Equal(after.tags[name], values) {
			return fmt.Errorf("%w: the format did not keep the new %s", ErrUnsafeEdit, name)
		}
	}
	for _, m := range []struct {
		before, after map[string][]string
		skip          map[string]bool
	}{
		{before.tags, after.tags, tagChanged},
		{before.raw, after.raw, rawChanged},
		{before.frames, after.frames, rawChanged},
	} {
		for name, values := range m.before {
			if !m.skip[strings.ToUpper(name)] && !sameValues(values, m.after[name]) {
				return fmt.Errorf("%w: %s changed", ErrUnsafeEdit, name)
			}
		}
	}
	return nil
}

func sameValues(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// renamedFrames are the ID3v2.3 frames that have another name in ID3v2.4, which the tag library writes.
var renamedFrames = map[string]string{
	"TYER": "TDRC", "TDAT": "TDRC", "TIME": "TDRC", "TORY": "TDOR", "IPLS": "TIPL",
}

// id3Tag is the ID3v2 tag at the start of a file, without its header.
type id3Tag struct {
	version byte
	unsync  bool
	data    []byte
}

// readID3Tag returns nil if the file does not start with an ID3v2 tag.
func readID3Tag(path string) (*id3Tag, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	head := make([]byte, 10)
	if _, err := io.ReadFull(f, head); err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(head, []byte("ID3")) {
		return nil, nil
	}
	tag := &id3Tag{version: head[3], unsync: head[5]&0x80 != 0, data: make([]byte, syncsafe(head[6:]))}
	if tag.version != 3 && tag.version != 4 {
		return nil, fmt.Errorf("%w: ID3v2.%d is too old", ErrUnsafeEdit, tag.version)
	}
	if head[5]&0x40 != 0 {
		return nil, fmt.Errorf("%w: extended ID3v2 header", ErrUnsafeEdit)
	}
	if _, err := io.ReadFull(f, tag.data); err != nil {
		return nil, errors.Join(ErrUnsafeEdit, err)
	}
	if tag.unsync && tag.version == 3 {
		tag.data = resync(tag.data)
	}
	return tag, nil
}

// next takes one frame off the tag. The id is empty after the last one.
func (t *id3Tag) next() (id string, payload []byte, err error) {
	if len(t.data) < 10 || t.data[0] == 0 {
		return "", nil, nil
	}
	head := t.data[:10]
	size := int(binary.BigEndian.Uint32(head[4:]))
	if t.version == 4 {
		size = syncsafe(head[4:])
	}
	if size > len(t.data)-10 {
		return "", nil, fmt.Errorf("%w: damaged ID3v2 tag", ErrUnsafeEdit)
	}
	payload = t.data[10 : 10+size]
	t.data = t.data[10+size:]
	if t.version == 4 {
		if head[9]&0x01 != 0 && len(payload) >= 4 {
			payload = payload[4:] // data length
		}
		if t.unsync || head[9]&0x02 != 0 {
			payload = resync(payload)
		}
	}
	return string(head[:4]), payload, nil
}

// readID3Frames lists the frames of the ID3v2 tag at the start of the file, if there is one. It does not
// rely on the tag library, which silently drops the frames it does not support. The values are only
// filled for binary frames: the tag library reads the others, and may encode the same text differently.
func readID3Frames(path string) (map[string][]string, error) {
	tag, err := readID3Tag(path)
	if err != nil || tag == nil {
		return nil, err
	}
	frames := map[string][]string{}
	for {
		id, payload, err := tag.next()
		if err != nil {
			return nil, err
		}
		if id == "" {
			return frames, nil
		}
		// The tag library finds user text by its description. TSIZ is the size of the audio, which is not lost
		if len(payload) == 0 || id == "TXXX" || id == "TSIZ" {
			continue
		}
		value := ""
		if isBinaryFrame(id) {
			value = string(payload)
		}
		if name, ok := renamedFrames[id]; ok && tag.version == 3 {
			if len(frames[name]) > 0 {
				continue // several old frames become a single one
			}
			id = name
		}
		frames[id] = append(frames[id], value)
	}
}

func isBinaryFrame(id string) bool {
	switch id {
	case "COMM", "USLT", "SYLT", "POPM", "APIC", "IPLS":
		return false
	}
	return id[0] != 'T' && id[0] != 'W'
}

// syncsafe reads a number stored in the lower 7 bits of 4 bytes.
func syncsafe(b []byte) int {
	return int(b[0]&0x7f)<<21 | int(b[1]&0x7f)<<14 | int(b[2]&0x7f)<<7 | int(b[3]&0x7f)
}

func resync(data []byte) []byte {
	return bytes.ReplaceAll(data, []byte{0xFF, 0x00}, []byte{0xFF})
}
