package songs

import (
	"encoding/binary"
	"os"
	"path/filepath"

	"github.com/navidrome/navidrome/core/audiohash"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.senan.xyz/taglib"
)

var _ = Describe("retag", func() {
	edit := Edit{Title: new("New title"), Artist: new("New artist"), Album: new("New album"), Genre: new("Jazz"), TrackNumber: new(7)}

	fixture := func(name string) string {
		GinkgoHelper()
		data, err := os.ReadFile(filepath.Join("tests/fixtures", name))
		Expect(err).ToNot(HaveOccurred())
		file := filepath.Join(GinkgoT().TempDir(), "song"+filepath.Ext(name))
		Expect(os.WriteFile(file, data, 0600)).To(Succeed())
		return file
	}
	contentsOf := func(file string) *contents {
		GinkgoHelper()
		c, err := readContents(file)
		Expect(err).ToNot(HaveOccurred())
		return c
	}

	DescribeTable("changes only the tags it was asked to",
		func(name string) {
			file := fixture(name)
			Expect(taglib.WriteTags(file, map[string][]string{
				taglib.Composer: {"Someone"}, "MY OWN TAG": {"kept"}, taglib.TrackNumber: {"3/12"},
			}, 0)).To(Succeed())
			original, err := os.ReadFile(file)
			Expect(err).ToNot(HaveOccurred())
			before := contentsOf(file)

			edited, err := retag(file, GinkgoT().TempDir(), edit)
			Expect(err).ToNot(HaveOccurred())
			Expect(os.ReadFile(file)).To(Equal(original), "retag must not touch the file itself")

			after := contentsOf(edited)
			Expect(after.audio).To(Equal(before.audio))
			Expect(after.images).To(Equal(before.images))
			Expect(after.tags).To(HaveKeyWithValue(taglib.Title, []string{"New title"}))
			Expect(after.tags).To(HaveKeyWithValue(taglib.Artist, []string{"New artist"}))
			Expect(after.tags).To(HaveKeyWithValue(taglib.Album, []string{"New album"}))
			Expect(after.tags).To(HaveKeyWithValue(taglib.TrackNumber, []string{"7/12"}))
			Expect(after.tags).To(HaveKeyWithValue(taglib.Composer, []string{"Someone"}))
			// WMA files cannot hold it in the first place
			Expect(after.tags["MY OWN TAG"]).To(Equal(before.tags["MY OWN TAG"]))
		},
		Entry("MP3", "test.mp3"),
		Entry("FLAC", "test.flac"),
		Entry("Ogg Vorbis", "test.ogg"),
		Entry("Opus", "test.opus"),
		Entry("MP4", "test.m4a"),
		Entry("WAV", "test.wav"),
		Entry("AIFF", "test.aiff"),
		Entry("WMA", "test.wma"),
		Entry("WavPack", "test.wv"),
	)

	It("refuses a format whose audio it cannot check", func() {
		_, err := retag(fixture("test.tak"), GinkgoT().TempDir(), edit)
		Expect(err).To(MatchError(ErrUnsafeEdit))
	})

	It("refuses a file with a frame that the tag library would drop", func() {
		frame := func(id string, payload string) []byte {
			b := binary.BigEndian.AppendUint32([]byte(id), uint32(len(payload)))
			return append(append(b, 0, 0), payload...)
		}
		frames := append(frame("TIT2", "\x00Old title"), frame("RVAD", "\x03\x10\x01\x02\x03\x04\x05\x06\x07\x08")...)
		data, err := os.ReadFile("tests/fixtures/no_replaygain.mp3")
		Expect(err).ToNot(HaveOccurred())
		audio := data[44:]
		file := filepath.Join(GinkgoT().TempDir(), "song.mp3")
		tag := append([]byte{'I', 'D', '3', 3, 0, 0, 0, 0, 0, byte(len(frames))}, frames...)
		Expect(os.WriteFile(file, append(tag, audio...), 0600)).To(Succeed())

		_, err = retag(file, GinkgoT().TempDir(), edit)
		Expect(err).To(MatchError(ErrUnsafeEdit))
		Expect(err).To(MatchError(ContainSubstring("RVAD")))
	})

	It("does nothing when the file already has the values", func() {
		file := fixture("test.flac")
		title := contentsOf(file).tags[taglib.Title][0]
		Expect(retag(file, GinkgoT().TempDir(), Edit{Title: &title})).To(BeEmpty())
	})

	DescribeTable("checkEdit notices everything that is lost",
		func(change func(c *contents)) {
			full := func() *contents {
				return &contents{
					audio:  audiohash.Sum{MD5: "a"},
					tags:   map[string][]string{"TITLE": {"New"}, "COMMENT": {"c"}},
					raw:    map[string][]string{"TIT2": {"New"}, "POPM:x": {"5"}},
					frames: map[string][]string{"PRIV": {"p1", "p2"}},
					images: [][]byte{{1}, {2}},
				}
			}
			changed := map[string][]string{taglib.Title: {"New"}}
			Expect(checkEdit(full(), full(), changed)).To(Succeed())
			after := full()
			change(after)
			Expect(checkEdit(full(), after, changed)).To(MatchError(ErrUnsafeEdit))
		},
		Entry("audio", func(c *contents) { c.audio.MD5 = "b" }),
		Entry("a picture", func(c *contents) { c.images = c.images[:1] }),
		Entry("another tag", func(c *contents) { delete(c.tags, "COMMENT") }),
		Entry("a tag of the format", func(c *contents) { delete(c.raw, "POPM:x") }),
		Entry("one of several binary frames", func(c *contents) { c.frames["PRIV"] = []string{"p1"} }),
		Entry("the new value", func(c *contents) { c.tags["TITLE"] = []string{"Ne"} }),
	)
})
