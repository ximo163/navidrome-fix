package songs

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = DescribeTable("safeFileName",
	func(name, expected string) { Expect(safeFileName(name)).To(Equal(expected)) },
	Entry("replaces separators and characters Windows refuses", `a/b\c:d?.mp3`, "a_b_c_d_.mp3"),
	Entry("shows names that would be hidden from the scanner", ".hidden.mp3", "hidden.mp3"),
	Entry("drops dots and spaces before the extension", "song. .mp3", "song.mp3"),
	Entry("keeps other scripts", "夜曲.flac", "夜曲.flac"),
	Entry("cuts long names between characters", strings.Repeat("夜", 100)+".mp3", strings.Repeat("夜", 65)+".mp3"),
	Entry("names a file that has only an extension", ".mp3", "_.mp3"),
)
