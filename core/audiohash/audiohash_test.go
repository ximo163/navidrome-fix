package audiohash_test

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/navidrome/navidrome/core/audiohash"
	"github.com/navidrome/navidrome/model"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.senan.xyz/taglib"
)

var _ = Describe("SumFile", func() {
	// copyOf returns a copy of a fixture that the test can change.
	copyOf := func(fixture string) string {
		GinkgoHelper()
		data, err := os.ReadFile(filepath.Join("tests/fixtures", fixture))
		Expect(err).ToNot(HaveOccurred())
		file := filepath.Join(GinkgoT().TempDir(), "song"+filepath.Ext(fixture))
		Expect(os.WriteFile(file, data, 0600)).To(Succeed())
		return file
	}
	sum := func(file string) audiohash.Sum {
		GinkgoHelper()
		s, err := audiohash.SumFile(file)
		Expect(err).ToNot(HaveOccurred())
		return s
	}
	// changeByte changes one byte, counted from the end of the file.
	changeByte := func(file string, fromEnd int) {
		GinkgoHelper()
		data, err := os.ReadFile(file)
		Expect(err).ToNot(HaveOccurred())
		data[len(data)-fromEnd] ^= 0x01
		Expect(os.WriteFile(file, data, 0600)).To(Succeed())
	}

	DescribeTable("ignores tags and covers, and nothing else",
		func(fixture string, audioFromEnd int) {
			file := copyOf(fixture)
			before := sum(file)
			Expect(before.Kind).To(Equal(model.AudioHashAudio))

			// Long enough to need more pages in Ogg files
			Expect(taglib.WriteTags(file, map[string][]string{
				taglib.Title: {"Another title"}, taglib.Comment: {strings.Repeat("long comment ", 20000)},
			}, taglib.Clear)).To(Succeed())
			Expect(sum(file)).To(Equal(before), "after changing tags")

			cover, err := os.ReadFile("tests/fixtures/artist/an-album/cover.jpg")
			Expect(err).ToNot(HaveOccurred())
			if err := taglib.WriteImage(file, cover); err == nil {
				Expect(sum(file)).To(Equal(before), "after adding a cover")
			}

			other := copyOf(fixture)
			changeByte(other, audioFromEnd)
			Expect(sum(other)).ToNot(Equal(before), "after changing the audio")
		},
		Entry("MP3", "test.mp3", 5000),
		Entry("MP3 with an old tag", "01 Invisible (RED) Edit Version.mp3", 5000),
		Entry("FLAC", "test.flac", 2000),
		Entry("Ogg Vorbis", "test.ogg", 2000),
		Entry("Opus", "test.opus", 1000),
		Entry("MP4", "test.m4a", 30000),
		Entry("WAV", "test.wav", 50000),
		Entry("AIFF", "test.aiff", 50000),
		Entry("WMA", "test.wma", 5000),
		Entry("WavPack", "test.wv", 30000),
	)

	It("reads the whole file when it does not know the format", func() {
		file := copyOf("test.tak")
		before := sum(file)
		Expect(before.Kind).To(Equal(model.AudioHashFile))
		changeByte(file, 1)
		Expect(sum(file)).ToNot(Equal(before))
	})

	DescribeTable("reads the whole file when it is damaged",
		func(fixture string, size int64) {
			file := copyOf(fixture)
			Expect(os.Truncate(file, size)).To(Succeed())
			Expect(sum(file).Kind).To(Equal(model.AudioHashFile))
		},
		Entry("cut inside the ID3 tag", "test.mp3", int64(1000)),
		Entry("cut inside a FLAC block", "test.flac", int64(30)),
		Entry("cut inside an Ogg page", "test.ogg", int64(5000)),
		Entry("cut inside an MP4 box", "test.m4a", int64(100)),
		Entry("empty", "test.wav", int64(0)),
	)
})
